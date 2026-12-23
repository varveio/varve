// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestOpenBackendAddsAndMovesAFilesystem adds and moves Filesystems through
// the production backend. This test binary takes every folder as the top
// of its own mount (TestMain), so the disk touched is temporary folders.
// The Filesystem that holds the home gets Varve's own folders; a marker is
// written only when asked, and a move writes none.
func TestOpenBackendAddsAndMovesAFilesystem(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	one, two := filepath.Join(dir, "one"), filepath.Join(dir, "two")
	for _, folder := range []string{one, two} {
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := Home(filepath.Join(dir, "home"))
	backend, closeRecord, err := OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	serve := wiredServer(t, backend)

	status, record := serve(http.MethodPost, "/api/v1/storage", `{"slug": "temp", "kind": "filesystem", "settings": {"path": `+swathtest.JSONFilesystemPath(dir)+`}}`)
	if status != http.StatusCreated || record["registration"] != nil {
		t.Fatalf("add the home's folder: %d %v", status, record)
	}
	if status, own := serve(http.MethodGet, "/api/v1/storage/temp/path?path=home", ""); status != http.StatusOK || own["path"] != "home" {
		t.Fatalf("the home is not registered: %d %v", status, own)
	}

	status, added := serve(http.MethodPost, "/api/v1/storage", `{"slug": "work", "kind": "filesystem", "settings": {"path": `+swathtest.JSONFilesystemPath(one)+`, "write_marker": true}}`)
	if status != http.StatusCreated {
		t.Fatalf("add: %d %v", status, added)
	}
	work := added["storage"].(map[string]any)
	id := work["id"].(string)
	if marker := added["marker"].(map[string]any); marker["outcome"] != "written" || marker["path"] != filepath.Join(one, ".varveio-fs") {
		t.Fatalf("marker = %v", marker)
	}
	if content, err := os.ReadFile(filepath.Join(one, ".varveio-fs")); err != nil || string(content) != id+"\n" {
		t.Fatalf("marker file = (%q, %v)", content, err)
	}

	if err := os.Mkdir(filepath.Join(one, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	const dataPath = "/api/v1/storage/work/path?path=data"
	if status, registration := serve(http.MethodPatch, dataPath+"&refresh=false", `{"description":"original disk"}`); status != http.StatusOK {
		t.Fatalf("register data: %d %v", status, registration)
	}
	status, before := serve(http.MethodGet, dataPath, "")
	if status != http.StatusOK {
		t.Fatalf("get data: %d %v", status, before)
	}

	// work requires its marker: a mount without it is refused, one with it
	// takes the move, and the move writes nothing.
	move := `{"kind": "filesystem", "settings": {"path": ` + swathtest.JSONFilesystemPath(two) + `}}`
	status, refused := serve(http.MethodPatch, "/api/v1/storage/work", move)
	if status != http.StatusConflict || refused["error"].(map[string]any)["details"].(map[string]any)["reason"] != "missing" {
		t.Fatalf("move to an unmarked mount: %d %v", status, refused)
	}
	if err := os.Rename(filepath.Join(one, ".varveio-fs"), filepath.Join(two, ".varveio-fs")); err != nil {
		t.Fatal(err)
	}
	// The marker has reappeared at the new mount. Simulate another volume
	// occupying the old mount with its own marker and an identically named
	// folder. The old row must refuse the refresh before publishing anything.
	const replacementID = "fs_01000000000000000000"
	oldMarker := filepath.Join(one, ".varveio-fs")
	if err := os.WriteFile(oldMarker, []byte(replacementID+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(one, "data", "replacement"), []byte("another volume"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, refused = serve(http.MethodPost, "/api/v1/storage/work/path/refresh?path=data", "{}")
	if status != http.StatusConflict || refused["error"].(map[string]any)["details"].(map[string]any)["reason"] != "marker_mismatch" {
		t.Fatalf("refresh on the replacement volume: %d %v", status, refused)
	}
	_, after := serve(http.MethodGet, dataPath, "")
	want, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(after)
	if err != nil || string(got) != string(want) {
		t.Fatalf("the old row changed: before %s, after %s (%v)", want, got, err)
	}
	if err := os.Remove(oldMarker); err != nil {
		t.Fatal(err)
	}

	status, moved := serve(http.MethodPatch, "/api/v1/storage/work", move)
	if status != http.StatusOK || moved["settings"].(map[string]any)["path"] != two || moved["id"] != id {
		t.Fatalf("move: %d %v", status, moved)
	}
	if _, err := os.Lstat(filepath.Join(one, ".varveio-fs")); err == nil {
		t.Fatal("the move wrote a marker at the old place")
	}

	// The old place, now unmarked and free, is added again as a new disk.
	status, again := serve(http.MethodPost, "/api/v1/storage", `{"slug": "fresh", "kind": "filesystem", "settings": {"path": `+swathtest.JSONFilesystemPath(one)+`}}`)
	if status != http.StatusCreated || again["storage"].(map[string]any)["id"] == id {
		t.Fatalf("add the old place: %d %v", status, again)
	}
}

// TestOpenBackendRepeatedAddRegistersTheOwnPaths adds the Filesystem that
// holds the home without registering Varve's own paths, as a process
// stopped after the add's commit leaves it. Repeating the add registers
// them.
func TestOpenBackendRepeatedAddRegistersTheOwnPaths(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backend, closeRecord, err := OpenBackend(t.Context(), Home(filepath.Join(dir, "home")), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	serve := wiredServer(t, backend)

	slug := "temp"
	if _, err := backend.Service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: dir, Slug: &slug}); err != nil {
		t.Fatal(err)
	}
	if status, own := serve(http.MethodGet, "/api/v1/storage/temp/path?path=home", ""); status != http.StatusNotFound {
		t.Fatalf("the home is registered before the repeat: %d %v", status, own)
	}

	if status, repeat := serve(http.MethodPost, "/api/v1/storage", `{"slug": "temp", "kind": "filesystem", "settings": {"path": `+swathtest.JSONFilesystemPath(dir)+`}}`); status != http.StatusOK {
		t.Fatalf("repeat: %d %v", status, repeat)
	}
	if status, own := serve(http.MethodGet, "/api/v1/storage/temp/path?path=home", ""); status != http.StatusOK || own["path"] != "home" {
		t.Fatalf("the home is not registered after the repeat: %d %v", status, own)
	}
}

// wiredServer serves backend through the handler the command line builds
// and answers each request's status and decoded body.
func wiredServer(t *testing.T, backend server.Backend) func(method, target, body string) (int, map[string]any) {
	handler := responsecheck.Handler(t, NewAPIHandler(backend))
	return func(method, target, body string) (int, map[string]any) {
		t.Helper()
		request := httptest.NewRequest(method, target, http.NoBody)
		if body != "" {
			request = httptest.NewRequest(method, target, strings.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
		}
		if method == http.MethodPatch {
			request.Header.Set("Content-Type", "application/merge-patch+json")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)

		var decoded map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("%s %s: %s: %v", method, target, response.Body, err)
		}
		return response.Code, decoded
	}
}
