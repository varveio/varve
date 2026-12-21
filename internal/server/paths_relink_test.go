// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/wire"
)

// TestRelinkWritesNewRegistrations registers two paths at one time and
// relinks them at another: both rows written carry the relink's time as
// registered_at and updated_at, no observation, and what was written on
// them, and the old paths are no longer registered.
func TestRelinkWritesNewRegistrations(t *testing.T) {
	record := newTestRecord(t)
	registerTime := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	relinkTime := time.Date(2026, 11, 28, 17, 30, 0, 0, time.UTC)
	now := registerTime
	record.backend.Service = teststorage.New(record.store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, func() time.Time { return now }, nil)
	record.backend.Observer = nil
	client := localClient(t, record.backend)
	ctx := t.Context()

	registerNew(t, client, apiv1.CreatePathRequest{
		Path:        "atlas",
		Description: wire.Of("Atlas experiments"),
		Tags:        wire.Of(map[string]*string{"project": new("atlas")}),
		Attributes:  wire.Of(map[string]any{"git.commit": "a1b2c3d"}),
	})
	registerNew(t, client, apiv1.CreatePathRequest{Path: "atlas/runs/42", Tags: wire.Of(map[string]*string{"retention": new("scratch")})})
	if err := os.Rename(filepath.Join(record.root, "atlas"), filepath.Join(record.root, "atlas-2026")); err != nil {
		t.Fatal(err)
	}

	now = relinkTime
	result := relinked(t, client, "atlas", "atlas-2026")

	moved := result.Paths
	if len(moved) != 2 || moved[0].FromPath != "atlas" || moved[1].FromPath != "atlas/runs/42" {
		t.Fatalf("moved = %+v", moved)
	}
	stored := make([]apiv1.Path, len(moved))
	for index, want := range []string{"atlas-2026", "atlas-2026/runs/42"} {
		response, err := client.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: want})
		if err != nil {
			t.Fatalf("%s: %v", want, err)
		}
		path := *response.JSON200
		stored[index] = path
		if !sameJSON(t, moved[index].Registration, path) {
			t.Fatalf("%s: answered %+v, stored %+v", want, moved[index].Registration, path)
		}
		if !path.RegisteredAt.Equal(relinkTime) || !path.UpdatedAt.Equal(relinkTime) || path.Observation != nil {
			t.Fatalf("%s: registered_at %s, updated_at %s, observation %v; want %s, %s, null", want, path.RegisteredAt, path.UpdatedAt, path.Observation, relinkTime, relinkTime)
		}
	}

	if parent := stored[0]; parent.Description == nil || *parent.Description != "Atlas experiments" || parent.Tags["project"] != "atlas" || parent.Attributes["git.commit"] != "a1b2c3d" {
		t.Fatalf("atlas-2026 = %+v", parent)
	}
	if child := stored[1]; child.Tags["retention"] != "scratch" || child.EffectiveTags["project"].InheritedFrom == nil || *child.EffectiveTags["project"].InheritedFrom != "atlas-2026" {
		t.Fatalf("atlas-2026/runs/42 = %+v", child)
	}
	for _, old := range []string{"atlas", "atlas/runs/42"} {
		_, err := client.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: old})
		wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
	}
}

// TestRelinkReadsOnlyTheLook relinks two measured paths through a service
// whose disk reports every call: the relink makes registerPath's look at
// each path it writes and nothing else, lists no folder and takes no
// observation.
func TestRelinkReadsOnlyTheLook(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	for _, path := range []string{"atlas", "atlas/runs/42"} {
		created := registerNew(t, client, apiv1.CreatePathRequest{Path: path, Tags: wire.Of(map[string]*string{"project": new("atlas")})})
		if created.Registration.Observation == nil {
			t.Fatalf("%s was not measured", path)
		}
	}
	if err := os.Rename(filepath.Join(record.root, "atlas"), filepath.Join(record.root, "atlas-2026")); err != nil {
		t.Fatal(err)
	}

	disk := &reportingDisk{t: t}
	service := teststorage.New(record.store, storage.Machine{Files: disk, Children: disk}, storage.Readers{}, nil, nil)
	record.backend.Service = service
	record.backend.Observer = storage.NewRefresher(record.store, disk, service, nil)
	record.backend.Refresher = record.backend.Observer
	client = localClient(t, record.backend)

	result := relinked(t, client, "atlas", "atlas-2026")
	if want := []string{"atlas-2026", "atlas-2026/runs/42"}; !slices.Equal(disk.looked, want) {
		t.Fatalf("looked at %q, want %q", disk.looked, want)
	}
	for _, moved := range result.Paths {
		if moved.Registration.Observation != nil {
			t.Fatalf("%s has an observation", moved.Registration.Path)
		}
	}
}

// TestRelinkMovesPathsRegisteredDuringTheLooks registers a path under the
// one relinked during the first look of each of three tries: each write
// finds the paths changed, the relink starts again, and on the fourth try
// every new path moves too, after a look of its own.
func TestRelinkMovesPathsRegisteredDuringTheLooks(t *testing.T) {
	record := newTestRecord(t)
	record.backend.Observer = nil
	client := localClient(t, record.backend)
	ctx := t.Context()
	registerNew(t, client, apiv1.CreatePathRequest{Path: "atlas"})
	if err := os.Rename(filepath.Join(record.root, "atlas"), filepath.Join(record.root, "atlas-2026")); err != nil {
		t.Fatal(err)
	}

	added := []string{"atlas/runs/43", "atlas/runs/44", "atlas/runs/45"}
	disk := &reportingDisk{t: t, duringLook: func(path string) string {
		if path == "atlas-2026" && len(added) > 0 {
			if _, err := record.store.RegisterPathWithMetadata(ctx, record.id, added[0], storage.RegisterPathInput{}, time.Now()); err != nil {
				t.Error(err)
			}
			added = added[1:]
		}
		return ""
	}}
	record.backend.Service = teststorage.New(record.store, storage.Machine{Files: disk}, storage.Readers{}, nil, nil)
	client = localClient(t, record.backend)

	result := relinked(t, client, "atlas", "atlas-2026")
	if want := []string{
		"atlas -> atlas-2026",
		"atlas/runs/43 -> atlas-2026/runs/43",
		"atlas/runs/44 -> atlas-2026/runs/44",
		"atlas/runs/45 -> atlas-2026/runs/45",
	}; !slices.Equal(movedPaths(result), want) {
		t.Fatalf("moved %q, want %q", movedPaths(result), want)
	}
	if want := []string{
		"atlas-2026",
		"atlas-2026", "atlas-2026/runs/43",
		"atlas-2026", "atlas-2026/runs/43", "atlas-2026/runs/44",
		"atlas-2026", "atlas-2026/runs/43", "atlas-2026/runs/44", "atlas-2026/runs/45",
	}; !slices.Equal(disk.looked, want) {
		t.Fatalf("looked at %q, want %q", disk.looked, want)
	}
}

// TestRelinkLooksAgainWhenTheDiskRespellsAMovedPath relinks a path with
// one under it while the destination is renamed in letter case only,
// between the look at the path and the look at the one under it, as on a
// disk that ignores case: the disk spells the path new and then the one
// under it New/runs/42. The relink starts again rather than write the
// path under it outside the path, and both move under New.
func TestRelinkLooksAgainWhenTheDiskRespellsAMovedPath(t *testing.T) {
	record := newTestRecord(t)
	record.backend.Observer = nil
	client := localClient(t, record.backend)
	registerNew(t, client, apiv1.CreatePathRequest{Path: "atlas"})
	registerNew(t, client, apiv1.CreatePathRequest{Path: "atlas/runs/42"})

	spellings := []string{"new", "New/runs/42", "New", "New/runs/42"}
	disk := &reportingDisk{t: t, duringLook: func(string) string {
		spelling := spellings[0]
		spellings = spellings[1:]
		return spelling
	}}
	record.backend.Service = teststorage.New(record.store, storage.Machine{Files: disk}, storage.Readers{}, nil, nil)
	client = localClient(t, record.backend)

	result := relinked(t, client, "atlas", "new")
	if want := []string{"atlas -> New", "atlas/runs/42 -> New/runs/42"}; !slices.Equal(movedPaths(result), want) {
		t.Fatalf("moved %q, want %q", movedPaths(result), want)
	}
	if want := []string{"new", "new/runs/42", "new", "New/runs/42"}; !slices.Equal(disk.looked, want) {
		t.Fatalf("looked at %q, want %q", disk.looked, want)
	}
}

// TestRelinkRefusesABodyOutsideItsSchema sends relink bodies that are not
// one to_path member: each is refused with INVALID_REQUEST before the
// storage is looked up, naming the member at fault and none for a body at
// fault as a whole, and nothing moves.
func TestRelinkRefusesABodyOutsideItsSchema(t *testing.T) {
	record := newTestRecord(t)
	record.backend.Observer = nil
	client := localClient(t, record.backend)
	handler := NewHandler(record.backend)
	registerNew(t, client, apiv1.CreatePathRequest{Path: "atlas"})

	for _, request := range []struct{ storage, body, field string }{
		{"work", `{"to_path":"new","to_storage":"archive"}`, "to_storage"},
		{"work", `{"to_path":"new","extra":true}`, "extra"},
		{"work", `{}`, "to_path"},
		{"missing", `{}`, "to_path"},
		{"work", `{"to_path":null}`, "to_path"},
		{"missing", `{"to_path":null}`, "to_path"},
		{"work", `null`, ""},
		{"missing", ` null `, ""},
	} {
		sent := httptest.NewRequest(http.MethodPost, "/api/v1/storage/"+request.storage+"/path/relink?path=atlas", strings.NewReader(request.body))
		sent.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, sent)

		var failure apiv1.Error
		if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil {
			t.Fatalf("%s: %s: %v", request.body, response.Body, err)
		}
		if response.Code != http.StatusBadRequest || failure.Error.Code != apiv1.ErrorCodeINVALIDREQUEST {
			t.Fatalf("%s to %s = %d %s, want 400 INVALID_REQUEST", request.body, request.storage, response.Code, response.Body)
		}
		field, named := failure.Error.Details["field"]
		if request.field == "" && named || request.field != "" && field != request.field {
			t.Fatalf("%s to %s names field %v, want %q", request.body, request.storage, field, request.field)
		}
	}

	if _, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: "atlas"}); err != nil {
		t.Fatalf("atlas: %v", err)
	}
	_, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: "new"})
	wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
}

// movedPaths writes each path a relink moved as "from -> to".
func movedPaths(result apiv1.RelinkResult) []string {
	moved := []string{}
	for _, path := range result.Paths {
		moved = append(moved, path.FromPath+" -> "+path.Registration.Path)
	}
	return moved
}

// reportingDisk is a Filesystem's disk that records each look and fails
// the test on any other read. duringLook, when set, runs inside each look
// with the path looked at, and answers the spelling the look returns, or
// "" for the disk's own.
type reportingDisk struct {
	t          *testing.T
	looked     []string
	duringLook func(path string) string
}

func (disk *reportingDisk) LookAtPath(ctx context.Context, locator, path string) (string, error) {
	disk.looked = append(disk.looked, path)
	if disk.duringLook != nil {
		if spelling := disk.duringLook(path); spelling != "" {
			return spelling, nil
		}
	}
	return localfs.Inspector{}.LookAtPath(ctx, locator, path)
}

func (disk *reportingDisk) InspectFilesystem(string) (storage.FilesystemRegistration, error) {
	disk.t.Error("the disk was inspected")
	return storage.FilesystemRegistration{}, errors.New("not read")
}

func (disk *reportingDisk) SameDirectory(storage.FilesystemRegistration, string) bool {
	disk.t.Error("a directory was compared")
	return false
}

func (disk *reportingDisk) ListFilesystemChildren(context.Context, *os.File, storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error) {
	disk.t.Error("a folder was listed")
	return storage.FilesystemContentsResult{}, errors.New("not read")
}

func (disk *reportingDisk) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	disk.t.Error("a path was read for an observation")
	return nil, errors.New("not read")
}

// registerNew registers a path, failing the test unless it is created.
func registerNew(t *testing.T, client *apiv1.ClientWithResponses, request apiv1.CreatePathRequest) apiv1.PathWriteResult {
	t.Helper()
	response, err := client.RegisterPathWithResponse(t.Context(), "work", request)
	if err != nil || response.JSON201 == nil {
		t.Fatalf("register %s = %v %s", request.Path, err, response.Body)
	}

	return *response.JSON201
}

// relinked relinks path to toPath in work, failing the test unless it is
// done.
func relinked(t *testing.T, client *apiv1.ClientWithResponses, path, toPath string) apiv1.RelinkResult {
	t.Helper()
	response, err := client.RelinkPathWithResponse(t.Context(), "work", &apiv1.RelinkPathParams{Path: path}, apiv1.RelinkRequest{ToPath: toPath})
	if err != nil {
		t.Fatalf("relink %s: %v", path, err)
	}
	if response.JSON200 == nil {
		t.Fatalf("relink %s: %s", path, response.Body)
	}

	return *response.JSON200
}
