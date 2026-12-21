// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/swathlist"
)

const refreshListingGate = "VARVE_TEST_REFRESH_LISTING_GATE"

// The production lister starts the current executable as its listing child.
// Hold that child open so its inventory is still active at the second request.
func init() {
	if !swathlist.IsChild(os.Args[1:]) {
		return
	}
	if gate := os.Getenv(refreshListingGate); gate != "" {
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(gate); err == nil {
				break
			}
			if time.Now().After(deadline) {
				os.Exit(1)
			}
		}
	}
	os.Exit(swathlist.RunChild(os.Stdin, os.Stdout, os.Stderr))
}

func TestRefreshRootStartsAndJoinsListing(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "release")
	t.Setenv(refreshListingGate, gate)
	serve := openRefreshHandler(t)
	t.Cleanup(func() {
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Error(err)
		}
	})
	addRefreshFilesystem(t, serve, "work", t.TempDir(), false)
	target := "/api/v1/storage/work/path/refresh?path="

	var first apiv1.CreateInventoryResult
	refreshRequestJSON(t, serve, http.MethodPost, target, "", http.StatusAccepted, &first)
	if !first.Created || first.Inventory.ID == "" || first.Inventory.Status != apiv1.InventoryStatusPending {
		t.Fatalf("first refresh = %+v", first)
	}

	waitForRefreshListing(t, serve, first.Inventory.ID)

	var second apiv1.CreateInventoryResult
	refreshRequestJSON(t, serve, http.MethodPost, target, `{"source":"live"}`, http.StatusAccepted, &second)
	if second.Created || second.Inventory.ID != first.Inventory.ID || second.Inventory.Status != apiv1.InventoryStatusRunning {
		t.Fatalf("second refresh = %+v, want join of %s", second, first.Inventory.ID)
	}

	var sourceOnly apiv1.Error
	refreshRequestJSON(t, serve, http.MethodPost, target, `{"source":"inventory"}`, http.StatusBadRequest, &sourceOnly)
	if sourceOnly.Error.Code != apiv1.ErrorCodeINVALIDREQUEST || sourceOnly.Error.Details["field"] != "source" {
		t.Fatalf("root with source inventory = %+v", sourceOnly.Error)
	}

	var failure apiv1.Error
	refreshRequestJSON(t, serve, http.MethodPost, target, `{"source":"inventory","inventory_id":"`+first.Inventory.ID+`"}`, http.StatusBadRequest, &failure)
	if failure.Error.Code != apiv1.ErrorCodeINVALIDREQUEST || failure.Error.Details["field"] != "source" {
		t.Fatalf("root with source inventory and inventory_id = %+v", failure.Error)
	}
	refreshRequestJSON(t, serve, http.MethodPost, target, `{"inventory_id":"`+first.Inventory.ID+`"}`, http.StatusBadRequest, &failure)
	if failure.Error.Code != apiv1.ErrorCodeINVALIDREQUEST || failure.Error.Details["field"] != "inventory_id" {
		t.Fatalf("root with inventory_id = %+v", failure.Error)
	}
}

func waitForRefreshListing(t *testing.T, serve http.Handler, id string) {
	t.Helper()
	target := "/api/v1/inventories/" + id
	deadline := time.Now().Add(5 * time.Second)
	for {
		var inventory apiv1.Inventory
		refreshRequestJSON(t, serve, http.MethodGet, target, "", http.StatusOK, &inventory)
		if inventory.Status == apiv1.InventoryStatusRunning {
			return
		}
		if inventory.Status != apiv1.InventoryStatusPending || time.Now().After(deadline) {
			t.Fatalf("inventory %s is %s, want running", id, inventory.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRefreshMachineReportsEachFilesystem(t *testing.T) {
	serve := openRefreshHandler(t)
	last := addRefreshFilesystem(t, serve, "zulu", t.TempDir(), false)
	missingRoot := t.TempDir()
	first := addRefreshFilesystem(t, serve, "alpha", missingRoot, true)
	if err := os.Rename(missingRoot, filepath.Join(t.TempDir(), "detached")); err != nil {
		t.Fatal(err)
	}

	machineID := filesystemSettings(t, last).MachineID
	target := "/api/v1/machines/" + machineID + "/refresh"
	var report apiv1.MachineRefresh
	refreshRequestJSON(t, serve, http.MethodPost, target, "", http.StatusAccepted, &report)
	if report.MachineID != machineID || len(report.Items) != 2 {
		t.Fatalf("machine refresh = %+v", report)
	}
	unreachable, started := report.Items[0], report.Items[1]
	if unreachable.StorageID != first.ID || unreachable.Slug == nil || *unreachable.Slug != "alpha" || unreachable.Created ||
		unreachable.Inventory != nil || unreachable.Error == nil || unreachable.Error.Code != apiv1.ErrorCodeSTORAGEUNREACHABLE {
		t.Fatalf("first item = %+v, want unreachable alpha", unreachable)
	}
	if started.StorageID != last.ID || started.Slug == nil || *started.Slug != "zulu" || !started.Created ||
		started.Inventory == nil || started.Error != nil {
		t.Fatalf("second item = %+v, want a new inventory for zulu", started)
	}
}

func openRefreshHandler(t *testing.T) http.Handler {
	t.Helper()
	return responsecheck.Handler(t, service.NewAPIHandler(openTestBackend(t)))
}

func openTestBackend(t *testing.T) server.Backend {
	t.Helper()
	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(filepath.Join(t.TempDir(), "home")), "test")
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
		"kind": "filesystem",
		"settings": map[string]any{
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
	settings, err := st.Settings.AsFilesystemSettings()
	if err != nil {
		t.Fatalf("decode filesystem settings: %v", err)
	}
	return settings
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
