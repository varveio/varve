// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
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

func TestCreateInventoryJoinsAListingUnderway(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "release")
	t.Setenv(refreshListingGate, gate)
	serve := openRefreshHandler(t)
	t.Cleanup(func() {
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Error(err)
		}
	})
	addRefreshFilesystem(t, serve, "work", t.TempDir(), false)
	const target = "/api/v1/storage/work/inventories"

	var first apiv1.CreateInventoryResult
	refreshRequestJSON(t, serve, http.MethodPost, target, "", http.StatusCreated, &first)
	if !first.Created || first.Inventory.ID == "" || first.Inventory.Status != apiv1.InventoryStatusPending {
		t.Fatalf("first listing = %+v", first)
	}

	waitForRefreshListing(t, serve, first.Inventory.ID)

	var second apiv1.CreateInventoryResult
	refreshRequestJSON(t, serve, http.MethodPost, target, "", http.StatusOK, &second)
	if second.Created || second.Inventory.ID != first.Inventory.ID || second.Inventory.Status != apiv1.InventoryStatusRunning {
		t.Fatalf("second listing = %+v, want join of %s", second, first.Inventory.ID)
	}
}

// TestRefreshPathRefusesTheRoot refuses it after the body and the storage, and
// before any member that a path below the root could be refused for.
func TestRefreshPathRefusesTheRoot(t *testing.T) {
	serve := openRefreshHandler(t)
	addRefreshFilesystem(t, serve, "work", t.TempDir(), false)
	for _, body := range []string{"", `{"source":"live"}`, `{"source":"inventory"}`, `{"max_entry_count":5}`, `{"inventory_id":"inv_d6jf8q0fctc5g3p2m7k0"}`} {
		var failure apiv1.Error
		refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage/work/path/refresh?path=", body, http.StatusBadRequest, &failure)
		if failure.Error.Code != apiv1.ErrorCodeINVALIDREQUEST || failure.Error.Details["field"] != "path" {
			t.Errorf("refresh of the root with %q = %+v, want INVALID_REQUEST of path", body, failure.Error)
		}
	}
	var failure apiv1.Error
	refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage/absent/path/refresh?path=", "", http.StatusNotFound, &failure)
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
