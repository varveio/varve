// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

// TestRemovedOptionsAreRefused sends each option the contract dropped
// because no server built it: each is refused INVALID_REQUEST naming it, as
// any member or value the contract does not have. The same request without
// it is answered as before.
func TestRemovedOptionsAreRefused(t *testing.T) {
	serve := openRefreshHandler(t)
	addRefreshFilesystem(t, serve, "work", t.TempDir(), false)

	for _, tc := range []struct {
		name, method, target, contentType, body, field, control string
	}{
		{"query sort kind", http.MethodPost, "/api/v1/paths/query", "application/json", `{"sort":"kind"}`, "sort", `{"sort":"size_bytes"}`},
		{"query sort tags", http.MethodPost, "/api/v1/paths/query", "application/json", `{"sort":"tags"}`, "sort", ""},
		{"create keep_previous", http.MethodPost, "/api/v1/storage/work/inventories", "application/json", `{"keep_previous":false}`, "keep_previous", ""},
		{"patch refresh_source", http.MethodPatch, "/api/v1/storage/work", "application/merge-patch+json", `{"refresh_source":"live"}`, "refresh_source", `{"live_listing":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if failure := requestError(t, serve, tc.method, tc.target, tc.contentType, tc.body); failure.Code != apiv1.ErrorCodeINVALIDREQUEST || failure.Details["field"] != tc.field {
				t.Fatalf("answered %+v, want INVALID_REQUEST for %s", failure, tc.field)
			}
			if tc.control == "" {
				return
			}
			if failure := requestError(t, serve, tc.method, tc.target, tc.contentType, tc.control); failure.Code != "" {
				t.Fatalf("without the option answered %+v, want success", failure)
			}
		})
	}
}

// A machine's usage report with parts resolves the machine and requires a counted inventory.
func TestMachineAnalysisRequiresAttachedInventory(t *testing.T) {
	serve := openRefreshHandler(t)
	filesystem := addRefreshFilesystem(t, serve, "work", t.TempDir(), false)
	target := "/api/v1/machines/" + filesystemSettings(t, filesystem).MachineID + "/usage?include=timeline&"

	machineID := filesystemSettings(t, filesystem).MachineID
	want := map[string]any{"machine_id": machineID, "reason": "no_inventory"}
	for _, path := range []string{target + "resolution=day", "/api/v1/machines/" + machineID + "/usage"} {
		var failure apiv1.Error
		refreshRequestJSON(t, serve, http.MethodGet, path, "", http.StatusConflict, &failure)
		if failure.Error.Code != apiv1.ErrorCodeINVENTORYREQUIRED || !reflect.DeepEqual(failure.Error.Details, want) {
			t.Fatalf("%s answered %q %v, want INVENTORY_REQUIRED %v", path, failure.Error.Code, failure.Error.Details, want)
		}
	}

	var failure apiv1.Error
	refreshRequestJSON(t, serve, http.MethodGet, target+"tag=project=atlas&tag=owner", "", http.StatusBadRequest, &failure)
	if failure.Error.Code != apiv1.ErrorCodeINVALIDREQUEST {
		t.Fatalf("invalid repeated tag answered %q, want INVALID_REQUEST", failure.Error.Code)
	}
}

func TestStorageAnalysisRequiresAttachedInventory(t *testing.T) {
	serve := openRefreshHandler(t)
	filesystem := addRefreshFilesystem(t, serve, "archive", t.TempDir(), false)

	const target = "/api/v1/storage/archive/usage?include=tags"
	const tagged = target + "&tag=kind=raw"
	want := map[string]any{"storage_id": filesystem.ID, "reason": "no_inventory"}
	for _, path := range []string{target, tagged, "/api/v1/storage/archive/usage"} {
		var failure apiv1.Error
		refreshRequestJSON(t, serve, http.MethodGet, path, "", http.StatusConflict, &failure)
		if failure.Error.Code != apiv1.ErrorCodeINVENTORYREQUIRED || !reflect.DeepEqual(failure.Error.Details, want) {
			t.Fatalf("%s answered %q %v, want INVENTORY_REQUIRED %v", path, failure.Error.Code, failure.Error.Details, want)
		}
	}

	var started apiv1.CreateInventoryResult
	refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage/archive/path/refresh?path=", "", http.StatusAccepted, &started)

	deadline := time.Now().Add(5 * time.Second)
	for {
		var inventory apiv1.Inventory
		refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/inventories/"+started.Inventory.ID, "", http.StatusOK, &inventory)
		if inventory.Status == apiv1.InventoryStatusCompleted && inventory.InUse {
			break
		}
		if (inventory.Status != apiv1.InventoryStatusPending && inventory.Status != apiv1.InventoryStatusRunning) || time.Now().After(deadline) {
			t.Fatalf("inventory %s is %s (in use: %t), want completed and in use", inventory.ID, inventory.Status, inventory.InUse)
		}
		time.Sleep(10 * time.Millisecond)
	}

	var analysis apiv1.PathUsage
	refreshRequestJSON(t, serve, http.MethodGet, tagged, "", http.StatusOK, &analysis)

	var usage apiv1.MachineUsage
	refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/machines/-/usage?depth=1", "", http.StatusOK, &usage)
	wantFrom := apiv1.FilesystemInventory{StorageID: filesystem.ID, InventoryID: started.Inventory.ID}
	if usage.Coverage != apiv1.CoverageFull || usage.ObservedFrom != wantFrom ||
		usage.UncountedFilesystems == nil || len(usage.UncountedFilesystems) != 0 {
		t.Fatalf("machine coverage = %q, observed_from = %+v, uncounted_filesystems = %#v; want full, %+v, []",
			usage.Coverage, usage.ObservedFrom, usage.UncountedFilesystems, wantFrom)
	}

	var members map[string]json.RawMessage
	refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/machines/-/usage?depth=1", "", http.StatusOK, &members)
	if _, found := members["direct_estimated_storage_cost"]; found {
		t.Fatal("machine usage report sends direct_estimated_storage_cost, which MachineUsage does not declare")
	}
}

// requestError serves one request and returns its error, or one with no
// code when it succeeded.
func requestError(t *testing.T, serve http.Handler, method, target, contentType, body string) apiv1.ErrorBody {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	request.Header.Set("Content-Type", contentType)
	response := httptest.NewRecorder()
	serve.ServeHTTP(response, request)
	if response.Code < 400 {
		return apiv1.ErrorBody{}
	}

	var envelope apiv1.Error
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("%s %s = %d: %s", method, target, response.Code, response.Body)
	}
	return envelope.Error
}
