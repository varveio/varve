// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// ownFolder is a partialFolder whose Varve home is top/home, inside the
// listed tree, so that its listing leaves out its own output folder,
// whose path, which Varve registers, is ownOutput.
type ownFolder struct {
	partialFolder
	ownOutput string
}

// newOwnFolder lists the inventory with Varve's home at top/home and a
// file in top, with top/locked unreadable before the listing when locked.
func newOwnFolder(t *testing.T) ownFolder {
	t.Helper()
	folder := newPartialFolderHome(t, false, "top/home")
	return ownFolder{partialFolder: folder, ownOutput: folder.OwnOutput(t, folder.inventory)}
}

// TestUnregisteredFolderHoldingVarvesHome refreshes top, which is not
// registered and holds Varve's home: the read is written into the
// inventory around the inventory's own folder, which it leaves out by
// design. The answer is full, the inventory too; the inventory's folder,
// registered by Varve, keeps the figure it had (not_reached), and
// require_full publishes the same read. With a folder of top that cannot
// be opened, the read publishes truncated by that one entry alone, and
// require_full refuses it.
func TestUnregisteredFolderHoldingVarvesHome(t *testing.T) {
	for _, test := range []struct {
		name        string
		locked      bool
		requireFull bool
	}{
		{name: "a folder read whole"},
		{name: "a folder read whole with require_full", requireFull: true},
		{name: "a folder with a locked folder", locked: true},
		{name: "a folder with a locked folder with require_full", locked: true, requireFull: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			folder := newOwnFolder(t)
			if err := os.WriteFile(filepath.Join(folder.work, "top", "new.txt"), []byte("new"), 0o644); err != nil {
				t.Fatal(err)
			}
			if test.locked {
				locked := filepath.Join(folder.work, "top", "locked")
				if err := os.MkdirAll(filepath.Join(locked, "inside"), 0o755); err != nil {
					t.Fatal(err)
				}
				swathtest.DenyCoverageRead(t, locked)
			}
			kept := folder.Observation(t, folder.ownOutput)

			request := `{}`
			if test.requireFull {
				request = `{"require_full":true}`
			}
			status, raw, answer := folder.refresh(t, "top", request)
			if test.locked && test.requireFull {
				if status != http.StatusConflict && status != http.StatusUnprocessableEntity || answer["error"].(map[string]any)["code"] != "INCOMPLETE_COVERAGE" {
					t.Fatalf("refresh = %d %s, want INCOMPLETE_COVERAGE", status, raw)
				}
				return
			}
			if status != http.StatusOK {
				t.Fatalf("refresh = %d %s, want it written into the inventory", status, raw)
			}

			coverage, unread := "full", int64(0)
			if test.locked {
				coverage, unread = "truncated", 1
			}
			swathtest.AssertUnreadCoverage(t, answer, coverage, unread)
			swathtest.AssertUnreadCoverage(t, folder.result(t), coverage, unread)
			if answer["unchanged_count"] != float64(1) {
				t.Fatalf("answer = %s, want the inventory's folder alone kept", raw)
			}
			if unchanged := answer["unchanged"].([]any)[0].(map[string]any); unchanged["path"] != folder.ownOutput || unchanged["reason"] != "not_reached" {
				t.Fatalf("kept = %v, want %s not_reached", unchanged, folder.ownOutput)
			}
			if got := folder.Observation(t, folder.ownOutput); got["observed_at"] != kept["observed_at"] || got["subtree"].(map[string]any)["file_count"] != kept["subtree"].(map[string]any)["file_count"] {
				t.Fatalf("the inventory's folder = %v, want the figure it had, %v", got, kept)
			}
			swathtest.AssertUnreadCoverage(t, folder.listerRecord.Get(t, "/api/v1/storage/work/usage?path=top/home"), "full", 0)
		})
	}
}

// TestRegisteredFolderHoldingVarvesHomeKeepsTheInventorysFolder refreshes
// top/home, Varve's home, which Varve registers: the read is written into
// the inventory around the inventory's own folder, which keeps the figure
// it had rather than one of nothing.
func TestRegisteredFolderHoldingVarvesHomeKeepsTheInventorysFolder(t *testing.T) {
	folder := newOwnFolder(t)
	kept := folder.Observation(t, folder.ownOutput)

	status, raw, answer := folder.refresh(t, "top/home", `{}`)
	if status != http.StatusOK {
		t.Fatalf("refresh = %d %s", status, raw)
	}
	if registration := answer["registration"].(map[string]any)["observation"].(map[string]any); registration["inventory_id"] == nil {
		t.Fatalf("answer = %s, want the read written into the inventory", raw)
	}
	if got := folder.Observation(t, folder.ownOutput); got["observed_at"] != kept["observed_at"] || got["subtree"].(map[string]any)["file_count"] != kept["subtree"].(map[string]any)["file_count"] {
		t.Fatalf("the inventory's folder = %v, want the figure it had, %v", got, kept)
	}
}

// TestInventoryReadInTheInventorysFolderKeepsWhatItHad refreshes a path
// registered in the inventory's own folder from the inventory, which left
// that folder out by design: the path is not reached and keeps what it
// had, never absent.
func TestInventoryReadInTheInventorysFolderKeepsWhatItHad(t *testing.T) {
	folder := newOwnFolder(t)
	inside := folder.ownOutput + "/inside"
	if err := os.Mkdir(filepath.Join(folder.work, filepath.FromSlash(inside)), 0o755); err != nil {
		t.Fatal(err)
	}
	if status, body := folder.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"`+inside+`","refresh":false}`); status != http.StatusCreated {
		t.Fatalf("register %s: %d %v", inside, status, body)
	}

	status, raw, answer := folder.refresh(t, inside, `{"source":"inventory"}`)
	if status != http.StatusOK {
		t.Fatalf("refresh = %d %s", status, raw)
	}
	if answer["unchanged_count"] != float64(1) || answer["unchanged"].([]any)[0].(map[string]any)["reason"] != "not_reached" {
		t.Fatalf("refresh = %s, want the path kept, not reached", raw)
	}
	if got := folder.Observation(t, inside); got != nil {
		t.Fatalf("%s = %v, want no figure, as before", inside, got)
	}
}

// TestUnregisteredFolderHoldingVarvesHomeWithManyUnreadFolders refreshes
// top, which is not registered and holds Varve's home, with more folders
// it cannot open than swath records by their places: swath splits the
// read around the inventory's own folder and records it in each piece by
// an unknown count. The read still publishes, truncated, as without the
// split.
func TestUnregisteredFolderHoldingVarvesHomeWithManyUnreadFolders(t *testing.T) {
	folder := newOwnFolder(t)
	const many = 1001
	for index := range many {
		locked := filepath.Join(folder.work, "top", "many", fmt.Sprintf("d%04d", index))
		if err := os.MkdirAll(filepath.Join(locked, "inside"), 0o755); err != nil {
			t.Fatal(err)
		}
		swathtest.DenyCoverageRead(t, locked)
	}
	before := folder.result(t)["manifest_digest"]

	status, raw, answer := folder.refresh(t, "top", `{}`)
	if status != http.StatusOK {
		t.Fatalf("refresh = %d %s, want it written into the inventory", status, raw)
	}
	swathtest.AssertUnreadCoverage(t, answer, "truncated", many)
	if result := folder.result(t); result["coverage"] != "truncated" || result["manifest_digest"] == before {
		t.Fatalf("inventory = %v, want a new truncated version", result)
	}
}
