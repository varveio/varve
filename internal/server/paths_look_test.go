// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

// TestRegisteringRefusesASymbolicLink registers paths at and through
// symbolic links on the disk, by createPath and by updatePath: each is
// refused with INVALID_PATH and nothing is registered.
func TestRegisteringRefusesASymbolicLink(t *testing.T) {
	record := newTestRecord(t)
	outside := t.TempDir()
	for name, target := range map[string]string{
		"atlas/latest": filepath.Join(record.root, "atlas", "runs", "42"),
		"elsewhere":    outside,
		"atlas/readme": filepath.Join(record.root, "atlas", "README.md"),
	} {
		testtemp.Symlink(t, target, filepath.Join(record.root, filepath.FromSlash(name)))
	}
	client := localClient(t, record.backend)
	ctx := t.Context()

	for _, path := range []string{"atlas/latest", "atlas/latest/result.txt", "elsewhere", "elsewhere/missing/below", "atlas/readme"} {
		t.Run(path, func(t *testing.T) {
			_, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: path})
			failure := wantFailure(t, err, apierr.CodeInvalidPath, http.StatusBadRequest)
			if !strings.Contains(failure.Message(), "symbolic link") || failure.Details()["path"] != path {
				t.Fatalf("refusal = %q %v", failure.Message(), failure.Details())
			}

			_, err = patchPath(t, client, "work", path, `{"tags":{"project":"atlas"}}`)
			wantFailure(t, err, apierr.CodeInvalidPath, http.StatusBadRequest)

			_, err = client.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: path})
			wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
		})
	}

	// The folder a link points to is registered by its own path, and a
	// path that does not exist is registered as it is spelled.
	for _, path := range []string{"atlas/runs/42", "atlas/new/later"} {
		response, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: path, Tags: wire.Of(map[string]*string{})})
		if err != nil || response.JSON201 == nil || response.JSON201.Registration.Path != path {
			t.Fatalf("%s: %v %s", path, err, response.Body)
		}
	}
}

// TestALinkMadeAfterRegistrationIsEdited edits a registered path that has
// since become a symbolic link: an edit of a registered path does not look
// at the disk.
func TestALinkMadeAfterRegistrationIsEdited(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	patched(t, client, "work", "atlas/runs", `{"tags":{"stage":"draft"}}`)
	runs := filepath.Join(record.root, "atlas", "runs")
	if err := os.Rename(runs, runs+".old"); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, runs+".old", runs)

	edited := patched(t, client, "work", "atlas/runs", `{"tags":{"stage":null}}`)
	if !edited.Changed || len(edited.Registration.Tags) != 0 {
		t.Fatalf("edit = %+v", edited)
	}
}

// foldingLook stands for a disk that ignores case, on which work's atlas
// folder is spelled Atlas.
type foldingLook struct {
	localfs.Inspector
}

func (foldingLook) LookAtPath(_ context.Context, _, path string) (string, error) {
	if strings.EqualFold(path, "atlas") || strings.HasPrefix(strings.ToLower(path), "atlas/") {
		return "Atlas" + path[len("atlas"):], nil
	}
	return path, nil
}

// TestOneFolderIsOnePath registers a folder in two spellings on a disk that
// ignores case: the second is a repeat, and the answer carries the
// spelling the disk returns.
func TestOneFolderIsOnePath(t *testing.T) {
	record := newTestRecord(t)
	record.backend.Service = teststorage.New(record.store, storage.Machine{Files: foldingLook{}, Children: localfs.NewSource("test")}, storage.Readers{}, nil, nil)
	client := localClient(t, record.backend)
	ctx := t.Context()

	first, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: "atlas"})
	if err != nil || first.JSON201 == nil || first.JSON201.Registration.Path != "Atlas" {
		t.Fatalf("first = %v %s", err, first.Body)
	}
	repeat, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: "ATLAS"})
	if err != nil || repeat.JSON200 == nil || repeat.JSON200.Created || repeat.JSON200.Registration.Path != "Atlas" {
		t.Fatalf("repeat = %v %s", err, repeat.Body)
	}
	edit := patched(t, client, "work", "atlas", `{"tags":{"project":"atlas"}}`)
	if edit.Created || edit.Registration.Path != "Atlas" {
		t.Fatalf("edit = %+v", edit)
	}
}

// TestARemovalOfAnUnregisteredLinkIsANoOp removes a tag from a symbolic
// link that is not registered: nothing would be registered, so nothing is
// looked at, and the answer is updatePath's no-op.
func TestARemovalOfAnUnregisteredLinkIsANoOp(t *testing.T) {
	record := newTestRecord(t)
	testtemp.Symlink(t, filepath.Join(record.root, "atlas"), filepath.Join(record.root, "latest"))
	client := localClient(t, record.backend)

	removed := patched(t, client, "work", "latest", `{"tags":{"stage":null}}`)
	if removed.Created || removed.Changed || removed.Registration != nil {
		t.Fatalf("removal = %+v", removed)
	}
}
