// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
)

func TestUsageRoutesReportMultiNameLimit(t *testing.T) {
	record, id, inventory, root := multiNameLimitFixture(t)
	previous := usage.MaxLinkedFiles
	usage.MaxLinkedFiles = 1
	t.Cleanup(func() { usage.MaxLinkedFiles = previous })

	wired := wiredRecord{Wired: swathtest.Wired{Handler: apiHandler(record.backend)}}
	for _, target := range []string{
		"/api/v1/storage/" + id + "/usage",
		"/api/v1/machines/-/usage?path=" + url.QueryEscape(root),
	} {
		status, body := wired.Call(t, http.MethodGet, target, "")
		failure, _ := body["error"].(map[string]any)
		details, _ := failure["details"].(map[string]any)
		if status != http.StatusConflict || failure["code"] != "INVENTORY_NOT_USABLE" ||
			details["reason"] != "multi_name_limit" || details["storage_id"] != id ||
			details["inventory_id"] != inventory ||
			failure["message"] != "the listing is readable, but this read reached its limit on files with several names" {
			t.Errorf("GET %s = %d %v, want 409 INVENTORY_NOT_USABLE with the multi-name limit message and input details", target, status, body)
		}
	}
}

func multiNameLimitFixture(t *testing.T) (*v1Record, string, string, string) {
	t.Helper()

	record := openV1Record(t)
	id, root := record.InventoryFilesystemID(t)
	swathtest.WriteMachineFiles(t, root, map[string]int{"h/a": 4, "h/b": 6, "note": 1})
	for _, name := range []string{"a", "b"} {
		if err := os.Link(filepath.Join(root, "h", name), filepath.Join(root, "h", name+"-copy")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := record.Register(t.Context(), id.String(), apiv1.CreatePathRequest{Path: "empty", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	inventory := record.ListInventory(t, id.String())
	if inventory.Status != apiv1.InventoryStatusCompleted || !inventory.InUse {
		t.Fatalf("inventory = %+v, want completed and in use", inventory)
	}

	record.limits.linkedFiles = 1
	return record, id.String(), inventory.ID, root
}
