// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/extid"
)

// TestAFilesystemAddAnswersTheFolderItRegistered adds a Filesystem whose
// folder the add registers; another call removes the folder and registers
// it again, with a description and no refresh, after the add commits and
// before its first observation claims the folder, or after that
// observation is published and before the add answers. Either way the add
// answers the registration it made, never the other call's, and the other
// call's stays unobserved: a first observation that finds the folder
// replaced failed with PATH_NOT_REGISTERED.
func TestAFilesystemAddAnswersTheFolderItRegistered(t *testing.T) {
	for _, published := range []bool{false, true} {
		record := newDiskRecord(t, "disk")
		lab := record.path(t, "disk/lab")
		replace := func() { replaceFolder(t, record, "work", "lab") }
		if published {
			record.adds.published = func() {
				record.adds.published = nil
				replace()
			}
		} else {
			record.adds.after = func() {
				record.adds.after = nil
				replace()
			}
		}

		added := record.add(t, body(`"slug": "work", `+folder(lab)), http.StatusCreated)
		result := added["registration_result"].(map[string]any)
		registration := result["registration"].(map[string]any)
		refresh := result["refresh"].(map[string]any)
		if result["created"] != true || registration["path"] != "lab" || registration["description"] != nil {
			t.Fatalf("published %t: registration = %v, want the folder the add registered", published, result)
		}
		if published && (refresh["outcome"] != "succeeded" || registration["observation"] == nil) {
			t.Fatalf("published %t: refresh %v, observation %v, want the one the add published", published, refresh, registration["observation"])
		}
		if failure, _ := refresh["error"].(map[string]any); !published && (refresh["outcome"] != "failed" || failure["code"] != "PATH_NOT_REGISTERED" || registration["observation"] != nil) {
			t.Fatalf("published %t: refresh %v, observation %v, want failed with PATH_NOT_REGISTERED", published, refresh, registration["observation"])
		}

		_, stored := record.serve(t, http.MethodGet, "/api/v1/storage/work/path?path=lab", "")
		if stored["description"] != "a replacement" || stored["observation"] != nil {
			t.Fatalf("published %t: stored = %v, want the other call's registration, unobserved", published, stored)
		}
	}
}

// TestAFilesystemAddAnswersWhatItsOwnFoldersWrote registers Varve's own
// folders after an add, as the server does: what that writes on the add's
// folder is in the answer, unless it removed the folder and registered it
// again, when the answer is the registration the add made.
func TestAFilesystemAddAnswersWhatItsOwnFoldersWrote(t *testing.T) {
	record := newDiskRecord(t, "disk")
	record.adds.ownFolders = func(_ context.Context, id extid.StorageID) {
		record.adds.ownFolders = nil
		if status, answer := record.serve(t, http.MethodPatch, "/api/v1/storage/"+id.String()+"/path?path=lab", `{"tags": {"owner": "varve"}}`); status != http.StatusOK {
			t.Errorf("tag the folder: %d %v", status, answer)
		}
	}
	added := record.add(t, body(`"slug": "work", `+folder(record.path(t, "disk/lab"))), http.StatusCreated)
	registration := added["registration_result"].(map[string]any)["registration"].(map[string]any)
	wantJSON(t, registration["tags"], `{"owner": "varve"}`)

	record.adds.ownFolders = func(context.Context, extid.StorageID) {
		record.adds.ownFolders = nil
		replaceFolder(t, record, "work", "other")
	}
	added = record.add(t, body(folder(record.path(t, "disk/other"))), http.StatusOK)
	result := added["registration_result"].(map[string]any)
	refresh := result["refresh"].(map[string]any)
	failure, _ := refresh["error"].(map[string]any)
	if result["registration"].(map[string]any)["description"] != nil || refresh["outcome"] != "failed" || failure["code"] != "PATH_NOT_REGISTERED" {
		t.Fatalf("registration = %v, want the one the add made, its observation failed with PATH_NOT_REGISTERED", result)
	}
}

// replaceFolder removes path from the storage and registers it again with
// a description and no refresh, as a concurrent call could.
func replaceFolder(t *testing.T, record diskRecord, storage, path string) {
	t.Helper()
	if status, answer := record.serve(t, http.MethodDelete, "/api/v1/storage/"+storage+"/path?path="+path+"&force=true", ""); status != http.StatusOK {
		t.Errorf("unregister %s: %d %v", path, status, answer)
	}
	created := `{"path": ` + quote(filepath.ToSlash(path)) + `, "description": "a replacement", "refresh": false}`
	if status, answer := record.serve(t, http.MethodPost, "/api/v1/storage/"+storage+"/paths", created); status != http.StatusCreated {
		t.Errorf("register %s: %d %v", path, status, answer)
	}
}
