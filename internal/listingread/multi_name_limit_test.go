// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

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

	record.limits.SetLinkedFiles(1)
	return record, id.String(), inventory.ID, root
}

func TestFolderPageReportsMultiNameLimitForReturnedRows(t *testing.T) {
	record, id, _, _ := multiNameLimitFixture(t)

	var cursor *string
	for _, name := range []string{"empty", "h", "note"} {
		page, err := record.Entries(t.Context(), id, apiv1.ListEntriesParams{Limit: new(1), Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if page.Listing.Coverage != apiv1.CoverageFull || len(page.Items) != 1 || page.Items[0].DisplayName != name {
			t.Fatalf("page for %q = %+v", name, page)
		}
		if name == "empty" {
			if subtree := page.Items[0].Subtree; subtree == nil || subtree.FileCount != 0 || len(page.Warnings) != 0 {
				t.Fatalf("empty directory = %+v, want its zero count and no warning", page)
			}
		} else if name == "h" {
			if page.Items[0].Subtree != nil || len(page.Warnings) != 1 || string(page.Warnings[0].Code) != "multi_name_limit" || page.Warnings[0].Count != 1 {
				t.Fatalf("warnings for %q = %+v, want one omitted folder total", name, page.Warnings)
			}
		} else if page.Items[0].Subtree != nil || len(page.Warnings) != 0 || page.Items[0].Entry == nil || page.Items[0].Entry.SizeBytes == nil || *page.Items[0].Entry.SizeBytes != 1 {
			t.Fatalf("page for the file should keep its length without a warning: %+v", page)
		}
		cursor = page.NextCursor
	}
}
