// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestLocatedListingIsTruncatedOnlyWhereAPlaceLies lists an inventory
// that could not read data/sub/locked and records where it lies: a page,
// a usage report, the patterns of a path and a registered path read from it are truncated, with
// that one entry, only where the place lies at or under them, and the
// locked folder's own row says why. A sibling folder has exact figures
// and no warning. A group stays truncated for the whole inventory: a
// file it counts may have another name in the unread folder, where a
// deeper registration would own it.
func TestLocatedListingIsTruncatedOnlyWhereAPlaceLies(t *testing.T) {
	folder := newPartialFolderLocked(t, true)

	sibling := folder.ListerRecord.Get(t, "/api/v1/storage/work/entries?path=data/sub/open")
	if listing := sibling["listing"].(map[string]any); listing["coverage"] != "full" || sibling["warnings"] != nil && len(sibling["warnings"].([]any)) > 0 {
		t.Fatalf("sibling page = %v, want full with no warning", sibling)
	}
	status, parent := folder.Serve(http.MethodGet, "/api/v1/storage/work/entries?path=data/sub", "")
	if status != http.StatusOK {
		t.Fatalf("parent page: %d %v", status, parent)
	}
	swathtest.AssertUnreadCoverage(t, parent["listing"].(map[string]any), "truncated", 1)
	if warnings := parent["warnings"].([]any); len(warnings) != 1 || warnings[0].(map[string]any)["count"] != float64(1) {
		t.Fatalf("parent warnings = %v, want one unread entry", warnings)
	}
	for _, item := range parent["items"].([]any) {
		row := item.(map[string]any)
		want := any(nil)
		if row["path"] == "data/sub/locked" {
			want = "permission_denied"
		}
		if row["issue"] != want {
			t.Fatalf("row %v has issue %v, want %v", row["path"], row["issue"], want)
		}
	}

	swathtest.AssertUnreadCoverage(t, folder.ListerRecord.Get(t, "/api/v1/storage/work/usage?path=data/sub/open"), "full", 0)
	swathtest.AssertUnreadCoverage(t, folder.ListerRecord.Get(t, "/api/v1/storage/work/usage?path=data"), "truncated", 1)
	swathtest.AssertUnreadCoverage(t, folder.ListerRecord.Get(t, "/api/v1/storage/work/path-patterns?path=data/sub/open"), "full", 0)
	swathtest.AssertUnreadCoverage(t, folder.ListerRecord.Get(t, "/api/v1/storage/work/path-patterns?path=data"), "truncated", 1)
	swathtest.AssertUnreadCoverage(t, folder.Observation(t, "data/sub/open"), "full", 0)
	swathtest.AssertUnreadCoverage(t, folder.Observation(t, "data"), "truncated", 1)

	_, storage := folder.Serve(http.MethodGet, "/api/v1/storage/work", "")
	_, query := folder.Serve(http.MethodPost, "/api/v1/paths/query", `{"include":["groups"],"group_by":["owner"],"filter":{"storage_ids":["`+storage["id"].(string)+`"]}}`)
	group := query["groups"].(map[string]any)["owner"].(map[string]any)["values"].([]any)[0].(map[string]any)
	if group["path_count"] != float64(4) || group["truncated_count"] != float64(4) {
		t.Fatalf("group = %v, want 4 paths, all truncated", group)
	}
}

// TestRefreshBelowALocatedPlaceKeepsIt lists the inventory with
// data/sub/locked unreadable, then, with it readable and holding a file
// the listing never saw, refreshes data/sub/locked/inner alone. The
// refresh restates the row of data/sub/locked and reads nothing else of
// it, so the place stays: the inventory, the usage, the page and the
// figure of data are still truncated by that one entry.
func TestRefreshBelowALocatedPlaceKeepsIt(t *testing.T) {
	folder := newPartialFolderLocked(t, true)
	if err := os.Chmod(folder.Locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder.Locked, "new.bin"), make([]byte, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, raw, _ := folder.refresh(t, "data/sub/locked/inner", `{}`); status != http.StatusOK {
		t.Fatalf("refresh: %d %s", status, raw)
	}

	swathtest.AssertUnreadCoverage(t, folder.result(t), "truncated", 1)
	swathtest.AssertUnreadCoverage(t, folder.ListerRecord.Get(t, "/api/v1/storage/work/usage?path=data"), "truncated", 1)
	page := folder.ListerRecord.Get(t, "/api/v1/storage/work/entries?path=data/sub/locked")
	swathtest.AssertUnreadCoverage(t, page["listing"].(map[string]any), "truncated", 1)
	if status, raw, _ := folder.refresh(t, "data", `{"source":"inventory"}`); status != http.StatusOK {
		t.Fatalf("refresh data: %d %s", status, raw)
	}
	swathtest.AssertUnreadCoverage(t, folder.Observation(t, "data"), "truncated", 1)
}

// TestLocatedListingLeavesVarvesOwnFolderOut lists an inventory with
// Varve's home inside data/home and data/sub/locked unreadable. The
// listing leaves out its own output folder by design, which is no unread
// entry: data/home, which holds it, reads full, and data, which holds it
// and the locked folder, is truncated by the one unread entry alone.
func TestLocatedListingLeavesVarvesOwnFolderOut(t *testing.T) {
	folder := newPartialFolderHome(t, true, "data/home")
	// Varve registers its own home.
	if status, raw, _ := folder.refresh(t, "data/home", `{"source":"inventory"}`); status != http.StatusOK {
		t.Fatalf("refresh data/home: %d %s", status, raw)
	}

	swathtest.AssertUnreadCoverage(t, folder.result(t), "truncated", 1)
	swathtest.AssertUnreadCoverage(t, folder.ListerRecord.Get(t, "/api/v1/storage/work/usage?path=data/home"), "full", 0)
	page := folder.ListerRecord.Get(t, "/api/v1/storage/work/entries?path=data/home")
	swathtest.AssertUnreadCoverage(t, page["listing"].(map[string]any), "full", 0)
	swathtest.AssertUnreadCoverage(t, folder.Observation(t, "data/home"), "full", 0)

	swathtest.AssertUnreadCoverage(t, folder.ListerRecord.Get(t, "/api/v1/storage/work/usage?path=data"), "truncated", 1)
	swathtest.AssertUnreadCoverage(t, folder.ListerRecord.Get(t, "/api/v1/storage/work/usage?path="), "truncated", 1)
	swathtest.AssertUnreadCoverage(t, folder.Observation(t, "data"), "truncated", 1)
}
