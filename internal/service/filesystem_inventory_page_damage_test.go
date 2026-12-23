// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

// damageableDirectoryListing gives each key its own part so damaging a data
// page for dir/nested/c.bin leaves the root's entries readable.
func damageableDirectoryListing(t *testing.T) (*v1Record, string, func()) {
	t.Helper()
	record := openV1Record(t)
	id, root := record.InventoryFilesystemID(t)
	swathtest.WriteMachineFiles(t, root, map[string]int{
		"a.txt": 1, "b.txt": 1, "c.txt": 1, "dir/b.txt": 10, "dir/nested/c.bin": 100,
		"e": 1, "f": 1, "g": 1, "h": 1,
	})
	dir := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{Source: root, Output: dir, PartMaxRows: 1, Metadata: "stat"}); err != nil {
		t.Fatal(err)
	}
	seedGroupInventory(t, record.backend, id, dir)

	return record, id.String(), func() {
		name := filepath.Join(dir, "data", "part-00006.parquet")
		f, err := os.OpenFile(name, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		// The single-row key page ends with the literal key. The size
		// page follows it. Keep the key, footer and indexes readable.
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		key := []byte("dir/nested/c.bin")
		offset := bytes.Index(data, key)
		if offset < 0 {
			t.Fatal("missing key in the one-row part")
		}
		if _, err := f.WriteAt(make([]byte, 12), int64(offset+len(key))); err != nil {
			t.Fatal(err)
		}
	}
}

func assertDamagedRead(t *testing.T, record *v1Record, route string) {
	t.Helper()
	wired := wiredRecord{Wired: swathtest.Wired{Handler: NewAPIHandler(record.backend)}}
	status, body := wired.Call(t, http.MethodGet, route, "")
	failure, _ := body["error"].(map[string]any)
	details, ok := failure["details"].(map[string]any)
	if status != http.StatusConflict || failure["code"] != "INVENTORY_NOT_USABLE" || !ok || details["reason"] != "unreadable" {
		t.Errorf("%s = %d %v, want 409 INVENTORY_NOT_USABLE with reason unreadable", route, status, body)
	}
}

func TestInventoryPageSkipsDamageUnderOffPageFolder(t *testing.T) {
	record, id, damage := damageableDirectoryListing(t)
	damage()
	page, err := record.Entries(t.Context(), id, apiv1.ListEntriesParams{Limit: new(1)})
	if err != nil {
		t.Errorf("first name page refused: %v", err)
	} else if len(page.Items) != 1 || page.Items[0].DisplayName != "a.txt" || page.Total == nil || *page.Total != 8 || page.Listing.Coverage != apiv1.CoverageFull || len(page.Warnings) != 0 {
		t.Errorf("first name page = %+v", page)
	}
	base := "/api/v1/storage/" + id
	assertDamagedRead(t, record, base+"/entries?path=dir/nested&limit=1")
	assertDamagedRead(t, record, base+"/usage?path=dir/nested&depth=0")
}

func TestInventoryContinuationReadsDamagedDirectory(t *testing.T) {
	record, id, damage := damageableDirectoryListing(t)
	params := apiv1.ListEntriesParams{Limit: new(1)}
	for range 3 {
		page, err := record.Entries(t.Context(), id, params)
		if err != nil || page.NextCursor == nil {
			t.Fatal(page, err)
		}
		params.Cursor = page.NextCursor
	}
	damage()
	assertDamagedRead(t, record, "/api/v1/storage/"+id+"/entries?limit=1&cursor="+url.QueryEscape(*params.Cursor))
}
