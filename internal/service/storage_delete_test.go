// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestOpenBackendRemovesABucketsOwnFolder removes a Bucket through the
// production backend, which gives the removal the record's home: the
// registration Varve wrote for the Bucket's own folder in the Filesystem
// that holds the home goes, and a path a person registered in that folder
// stays with its tag.
func TestOpenBackendRemovesABucketsOwnFolder(t *testing.T) {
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

	status, added := serve(http.MethodPost, "/api/v1/storage", `{"slug": "temp", "kind": "filesystem", "settings": {"path": `+swathtest.JSONFilesystemPath(dir)+`}}`)
	if status != http.StatusCreated {
		t.Fatalf("add the home's folder: %d %v", status, added)
	}
	holder, err := extid.ParseStorageID(added["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	status, bucket := serve(http.MethodPost, "/api/v1/storage", `{"slug": "archive", "kind": "bucket", "protocol": "gcs", "settings": {"bucket": "example-results"}}`)
	if status != http.StatusCreated {
		t.Fatalf("add the Bucket: %d %v", status, bucket)
	}
	id := bucket["storage"].(map[string]any)["id"].(string)

	// Varve's row for the Bucket's own folder, as its first inventory
	// writes it, and a person's path inside that folder.
	ownFolder := "home/inventories/" + id
	input := storage.RegisterPathInput{Tags: map[string]string{"varve.storage_id": id}}
	if _, err := swathtest.RecordStore(t, backend).ApplyRegistrationsAtomically(t.Context(), holder, []storage.RegistrationWrite{{Path: ownFolder, Input: input}}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	notes := ownFolder + "/notes"
	if status, answer := serve(http.MethodPost, "/api/v1/storage/temp/paths", `{"path": "`+notes+`", "tags": {"keep": "yes"}}`); status != http.StatusCreated {
		t.Fatalf("register notes: %d %v", status, answer)
	}

	if status, answer := serve(http.MethodDelete, "/api/v1/storage/archive", ""); status != http.StatusOK || answer["path_count"] != 0.0 {
		t.Fatalf("delete: %d %v", status, answer)
	}

	if status, answer := serve(http.MethodGet, "/api/v1/storage/temp/path?path="+url.QueryEscape(ownFolder), ""); status != http.StatusNotFound {
		t.Fatalf("the own folder is still registered: %d %v", status, answer)
	}
	status, kept := serve(http.MethodGet, "/api/v1/storage/temp/path?path="+url.QueryEscape(notes), "")
	if status != http.StatusOK {
		t.Fatalf("notes is gone: %d %v", status, kept)
	}
	if tags, _ := kept["tags"].(map[string]any); tags["keep"] != "yes" {
		t.Fatalf("notes = %v", kept)
	}
}

// homeHolder opens a record whose home is home in a fresh folder, adds
// that folder as the Filesystem temp, which holds the home, and serves
// the record's API. It also returns the home, for restarted.
func homeHolder(t *testing.T) (func(method, target, body string) (int, map[string]any), Home) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := Home(filepath.Join(dir, "home"))
	backend, closeRecord, err := OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	serve := wiredServer(t, backend)

	if status, added := serve(http.MethodPost, "/api/v1/storage", `{"slug": "temp", "kind": "filesystem", "settings": {"path": `+swathtest.JSONFilesystemPath(dir)+`}}`); status != http.StatusCreated {
		t.Fatalf("add the home's folder: %d %v", status, added)
	}
	return serve, home
}

// restarted opens the record of home again as a server does, lets the
// server's registration of Varve's own folders finish, and serves the
// record's API.
func restarted(t *testing.T, home Home) func(method, target, body string) (int, map[string]any) {
	t.Helper()
	selected, err := OpenServer(t.Context(), home, "1", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = selected.Close() })

	selected.registerOwnFolders(t.Context())
	return wiredServer(t, selected.backend)
}

// TestDeleteHomeHolderExemptsTheHomeVarveRegistered removes, without
// force, the Filesystem that holds the home and nothing else, at once and
// after a restart: the home's row Varve wrote is Varve's alone.
func TestDeleteHomeHolderExemptsTheHomeVarveRegistered(t *testing.T) {
	for _, restart := range []bool{false, true} {
		serve, home := homeHolder(t)
		if restart {
			serve = restarted(t, home)
		}

		if status, answer := serve(http.MethodDelete, "/api/v1/storage/temp", ""); status != http.StatusOK || answer["path_count"] != 0.0 {
			t.Fatalf("restart %v: delete: %d %v", restart, status, answer)
		}
	}
}

// TestHomeVarveRegisteredHasNoVarveAttribute reads the home's row Varve
// wrote, at once and after a restart: Varve marks the row as its own only
// in the record, so the row's answer has its description and no
// varve.home attribute.
func TestHomeVarveRegisteredHasNoVarveAttribute(t *testing.T) {
	for _, restart := range []bool{false, true} {
		serve, home := homeHolder(t)
		if restart {
			serve = restarted(t, home)
		}

		status, answer := serve(http.MethodGet, "/api/v1/storage/temp/path?path=home", "")
		if status != http.StatusOK || answer["description"] != "Varve's record: its database and its inventories." {
			t.Fatalf("restart %v: the home: %d %v", restart, status, answer)
		}
		attributes, _ := answer["attributes"].(map[string]any)
		if _, ok := attributes["varve.home"]; ok {
			t.Fatalf("restart %v: the home has the attribute varve.home: %v", restart, answer)
		}
	}
}

// TestDeleteHomeHolderCountsAHomeAPersonRegistered removes, without
// force, the Filesystem that holds the home after a person has
// registered the home again with the description Varve gives it, at once
// and after a restart that registers Varve's own folders: the description
// is no proof that Varve wrote the row, and a restart does not make the
// row Varve's, so the row counts and stays.
func TestDeleteHomeHolderCountsAHomeAPersonRegistered(t *testing.T) {
	for _, restart := range []bool{false, true} {
		serve, home := homeHolder(t)
		homePath := "/api/v1/storage/temp/path?path=home"
		if status, answer := serve(http.MethodDelete, homePath+"&force=true", ""); status != http.StatusOK {
			t.Fatalf("unregister the home: %d %v", status, answer)
		}
		body := `{"path": "home", "description": "Varve's record: its database and its inventories."}`
		if status, answer := serve(http.MethodPost, "/api/v1/storage/temp/paths", body); status != http.StatusCreated {
			t.Fatalf("register the home: %d %v", status, answer)
		}
		if restart {
			serve = restarted(t, home)
		}

		status, answer := serve(http.MethodDelete, "/api/v1/storage/temp", "")
		failure, _ := answer["error"].(map[string]any)
		details, _ := failure["details"].(map[string]any)
		if status != http.StatusConflict || details["path_count"] != 1.0 {
			t.Fatalf("restart %v: delete: %d %v", restart, status, answer)
		}
		if status, answer := serve(http.MethodGet, homePath, ""); status != http.StatusOK {
			t.Fatalf("restart %v: the home is gone: %d %v", restart, status, answer)
		}
	}
}
