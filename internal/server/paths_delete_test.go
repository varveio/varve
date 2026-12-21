// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

func deletePath(t *testing.T, client *apiv1.ClientWithResponses, storageParam, path string, force *bool) (*apiv1.UnregisterPathResponse, error) {
	t.Helper()
	return client.UnregisterPathWithResponse(t.Context(), storageParam, &apiv1.UnregisterPathParams{Path: path, Force: force})
}

// deleted answers an unregistration the handler accepted.
func deleted(t *testing.T, client *apiv1.ClientWithResponses, storageParam, path string, force *bool) apiv1.Path {
	t.Helper()
	response, err := deletePath(t, client, storageParam, path, force)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusOK || response.JSON200 == nil {
		t.Fatalf("delete %q = %d %s", path, response.StatusCode(), response.Body)
	}
	return *response.JSON200
}

func wantFailureDetails(t *testing.T, failure *apierr.Error, want map[string]any) {
	t.Helper()
	if !sameJSON(t, failure.Details(), want) {
		t.Fatalf("details = %v, want %v", failure.Details(), want)
	}
}

// TestDeletePathRefusesMetadataUnlessForced unregisters a path with a
// description, tags and attributes: without force nothing changes and the
// refusal names what it holds; with force its row goes, with what belongs
// to it, and the path below stays and inherits from the root.
func TestDeletePathRefusesMetadataUnlessForced(t *testing.T) {
	for _, name := range []string{"local", "http"} {
		t.Run(name, func(t *testing.T) {
			record := newTestRecord(t)
			client := clients(t, NewHandler(record.backend))[name]
			storageID := record.id.String()

			patched(t, client, "work", "", `{"tags": {"site": "lab-2"}}`)
			patched(t, client, "work", "atlas", `{"description": "Atlas experiments", "tags": {"project": "atlas", "retention": "keep"}, "attributes": {"seed": 7, "git.commit": "a1b2c3d"}}`)
			off := false
			if _, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas/runs/42", Refresh: &off}); err != nil {
				t.Fatal(err)
			}
			before := getPath(t, client, "atlas")

			for _, force := range []*bool{nil, &off} {
				_, err := deletePath(t, client, "work", "atlas", force)
				failure := wantFailure(t, err, apierr.CodePathHasMetadata, http.StatusConflict)
				if failure.Message() != "atlas has a description, 2 tags and 2 attributes; unregistering it would delete them" {
					t.Fatalf("message = %q", failure.Message())
				}
				wantFailureDetails(t, failure, map[string]any{
					"storage_id":     storageID,
					"path":           "atlas",
					"description":    true,
					"tag_keys":       []string{"project", "retention"},
					"attribute_keys": []string{"git.commit", "seed"},
				})
			}
			if refused := getPath(t, client, "atlas"); !sameJSON(t, refused, before) {
				t.Fatalf("after the refusal = %+v, want %+v", refused, before)
			}

			on := true
			removed := deleted(t, client, storageID, "atlas", &on)
			if !sameJSON(t, removed, before) {
				t.Fatalf("answer = %+v, want the path as it was %+v", removed, before)
			}

			_, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: "atlas"})
			failure := wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
			wantFailureDetails(t, failure, map[string]any{"storage_id": storageID, "path": "atlas", "nearest_registered_path": ""})

			below := getPath(t, client, "atlas/runs/42")
			site := below.EffectiveTags["site"]
			if len(below.EffectiveTags) != 1 || !site.Inherited || site.InheritedFrom == nil || *site.InheritedFrom != "" || site.Value != "lab-2" {
				t.Fatalf("the path below inherits %+v", below.EffectiveTags)
			}

			// Registered again, the path has nothing of what its row held.
			again := patched(t, client, "work", "atlas", `{"tags": {"retention": "keep"}}`).Registration
			if again.Description != nil || len(again.Attributes) != 0 || len(again.Tags) != 1 {
				t.Fatalf("registered again = %+v", again)
			}
		})
	}
}

// TestDeletePathWithoutMetadata unregisters a path that holds nothing
// without force, and refuses a path that is not registered, the root and
// requests the contract refuses.
func TestDeletePathWithoutMetadata(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	storageID := record.id.String()
	patched(t, client, "work", "", `{"tags": {"site": "lab-2"}}`)
	patched(t, client, "work", "atlas", `{"tags": {"project": "atlas"}}`)
	off := false
	if _, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas/runs", Refresh: &off}); err != nil {
		t.Fatal(err)
	}

	removed := deleted(t, client, "work", "atlas/runs", nil)
	if removed.Path != "atlas/runs" || len(removed.Tags) != 0 || removed.EffectiveTags["project"].Value != "atlas" {
		t.Fatalf("answer = %+v", removed)
	}

	_, err := deletePath(t, client, "work", "atlas/runs", nil)
	failure := wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
	wantFailureDetails(t, failure, map[string]any{"storage_id": storageID, "path": "atlas/runs", "nearest_registered_path": "atlas"})

	on := true
	for _, force := range []*bool{nil, &off, &on} {
		_, err = deletePath(t, client, "work", "", force)
		failure = wantFailure(t, err, apierr.CodePathIsRoot, http.StatusConflict)
		wantFailureDetails(t, failure, map[string]any{"storage_id": storageID})
	}
	if root := getPath(t, client, ""); root.Tags["site"] != "lab-2" {
		t.Fatalf("root after the refusals = %+v", root)
	}

	_, err = deletePath(t, client, "wrok", "atlas", &on)
	wantFailure(t, err, apierr.CodeStorageNotFound, http.StatusNotFound)
	_, err = deletePath(t, client, "work", "/atlas", &on)
	wantFailure(t, err, apierr.CodeInvalidPath, http.StatusBadRequest)
	if atlas := getPath(t, client, "atlas"); atlas.Tags["project"] != "atlas" {
		t.Fatalf("atlas after the refusals = %+v", atlas)
	}
}

// TestUnregisterHoldsTheSlugInItsTransaction names the storage by a slug
// that is not its own, as a rename between the handler's lookup and the
// write would leave it: nothing is deleted.
func TestUnregisterHoldsTheSlugInItsTransaction(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	off := false
	if _, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas", Refresh: &off}); err != nil {
		t.Fatal(err)
	}

	err := record.backend.Service.UnregisterPath(t.Context(), storage.NamedStorage{ID: record.id, Slug: "renamed"}, "atlas", true, func(storage.MetadataState) error { return nil })
	wantFailure(t, err, apierr.CodeFilesystemNotFound, http.StatusNotFound)
	if atlas := getPath(t, client, "atlas"); atlas.Path != "atlas" {
		t.Fatalf("atlas after the refusal = %+v", atlas)
	}
}

// TestDeletePathRefusalListsEmptyKeys refuses a path whose only metadata is
// a description: the keys it does not hold are empty lists, not null.
func TestDeletePathRefusalListsEmptyKeys(t *testing.T) {
	for _, name := range []string{"local", "http"} {
		t.Run(name, func(t *testing.T) {
			record := newTestRecord(t)
			client := clients(t, NewHandler(record.backend))[name]
			patched(t, client, "work", "atlas", `{"description": "Atlas experiments"}`)

			_, err := deletePath(t, client, "work", "atlas", nil)
			failure := wantFailure(t, err, apierr.CodePathHasMetadata, http.StatusConflict)
			wantFailureDetails(t, failure, map[string]any{
				"storage_id":     record.id.String(),
				"path":           "atlas",
				"description":    true,
				"tag_keys":       []string{},
				"attribute_keys": []string{},
			})
		})
	}
}

// TestDeletePathUnanswerableKeepsTheRow deletes a path whose observation
// the contract's Path cannot carry, one read from an inventory the record
// does not name: the answer fails and the path stays registered.
func TestDeletePathUnanswerableKeepsTheRow(t *testing.T) {
	database := filepath.Join(t.TempDir(), "varve.db")
	store, err := sqlite.Open(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	service := teststorage.New(store, storage.Machine{
		Files:     localfs.Inspector{},
		Children:  localfs.NewSource("test"),
		Locate:    localfs.CurrentMountLocator(),
		Markers:   localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()},
		MountTops: localfs.CurrentMountTops(),
	}, storage.Readers{}, nil, nil)

	slug := "work"
	if _, err := service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: t.TempDir(), Slug: &slug}); err != nil {
		t.Fatal(err)
	}

	client := localClient(t, Backend{Service: service, Store: store})
	off := false
	if _, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas", Refresh: &off}); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), `UPDATE paths
SET
  kind = 'directory',
  coverage = 'full',
  subtree_file_count = 0,
  subtree_size_bytes = 0,
  observed_at = '2026-11-24T03:10:00.000000000Z',
  permission_denied_count = 0,
  nested_mount_count = 0,
  symlink_count = 0,
  over_budget_count = 0,
  io_error_count = 0,
  observation_source = 'inventory',
  observation_run = ?
WHERE path = 'atlas'`, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}

	on := true
	_, err = deletePath(t, client, "work", "atlas", &on)
	wantFailure(t, err, apierr.CodeInternal, http.StatusInternalServerError)

	// The path stays registered: getPath fails on the same observation.
	_, err = client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: "atlas"})
	wantFailure(t, err, apierr.CodeInternal, http.StatusInternalServerError)

	var rows int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM paths WHERE path = 'atlas'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("atlas rows after the failed delete = %d, want 1", rows)
	}
}
