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
