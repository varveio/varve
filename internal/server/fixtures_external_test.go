// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/sqlite"
)

func testServiceOptions() service.Options {
	return service.Options{
		MountLocator: func(_ context.Context, directory string) (mounts.Location, error) {
			return mounts.Location{Point: directory}, nil
		},
	}
}

// decodeRefusal is the refusal in the body of response, which it closes, and
// the zero one when the body holds none.
func decodeRefusal(response *http.Response) apiv1.ErrorBody {
	defer response.Body.Close()
	var envelope apiv1.Error
	if json.NewDecoder(response.Body).Decode(&envelope) != nil {
		return apiv1.ErrorBody{}
	}
	return envelope.Error
}

// refused is the code and details of answer, a decoded refusal.
func refused(answer map[string]any) (code any, details map[string]any) {
	refusal, _ := answer["error"].(map[string]any)
	details, _ = refusal["details"].(map[string]any)
	return refusal["code"], details
}

func openRefreshHandler(t *testing.T) http.Handler {
	t.Helper()
	return responsecheck.Handler(t, service.NewAPIHandler(openTestBackend(t)))
}

func openTestBackend(t *testing.T) server.Backend {
	t.Helper()
	backend, closeRecord, err := service.OpenBackendWith(t.Context(), service.Home(filepath.Join(t.TempDir(), "home")), "test", testServiceOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	return backend
}

// recordStore is the record's own store, which service.OpenBackend
// composes backend over, for writes the API does not make.
func recordStore(t *testing.T, backend server.Backend) *sqlite.Store {
	t.Helper()
	store, ok := backend.Store.(*sqlite.Store)
	if !ok {
		t.Fatalf("backend reads %T, not the record's own store", backend.Store)
	}
	return store
}

func addRefreshFilesystem(t *testing.T, serve http.Handler, slug, path string, marker bool) apiv1.Storage {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"slug": slug,
		"filesystem": map[string]any{
			"path":         path,
			"write_marker": marker,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var filesystem apiv1.CreateStorageResult
	refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage", string(body), http.StatusCreated, &filesystem)
	return filesystem.Storage
}

func refreshRequestJSON(t *testing.T, serve http.Handler, method, target, body string, status int, result any) {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	} else {
		request.Body = http.NoBody
	}
	response := httptest.NewRecorder()
	serve.ServeHTTP(response, request)
	if response.Code != status {
		t.Fatalf("%s %s = %d, want %d: %s", method, target, response.Code, status, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), result); err != nil {
		t.Fatalf("decode %s: %v", response.Body, err)
	}
}

func filesystemSettings(t *testing.T, st apiv1.Storage) apiv1.FilesystemSettings {
	t.Helper()
	if st.Filesystem == nil {
		t.Fatalf("storage %s has no filesystem settings", st.ID)
	}
	return *st.Filesystem
}

// refreshAndWaitInUse refreshes the storage slug from its root and waits
// for that inventory to complete and be the one in use.
func refreshAndWaitInUse(t *testing.T, serve http.Handler, slug string) apiv1.CreateInventoryResult {
	t.Helper()
	var started apiv1.CreateInventoryResult
	refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage/"+slug+"/path/refresh?path=", "", http.StatusAccepted, &started)

	deadline := time.Now().Add(5 * time.Second)
	for {
		var inventory apiv1.Inventory
		refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/inventories/"+started.Inventory.ID, "", http.StatusOK, &inventory)
		if inventory.Status == apiv1.InventoryStatusCompleted && inventory.InUse {
			return started
		}
		if (inventory.Status != apiv1.InventoryStatusPending && inventory.Status != apiv1.InventoryStatusRunning) || time.Now().After(deadline) {
			t.Fatalf("inventory %s is %s (in use: %t), want completed and in use", inventory.ID, inventory.Status, inventory.InUse)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
