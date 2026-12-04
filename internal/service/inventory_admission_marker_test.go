// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/localfs"
)

// TestAListingRequiresAMarkerWrittenAfterItsPlaceWasRead holds a create
// of a listing of work after it has read where work is, and a resume as it
// reads the active inventory, before it reads where work is, while work
// expects no marker. A marker is written meanwhile, and the volume is then
// unmounted: the folder left at work's path has no marker. The listing
// must be admitted on what the record expects as it is admitted, so it is
// refused as FILESYSTEM_NOT_REACHABLE, on the wire STORAGE_UNREACHABLE for
// a missing marker, and no child is started.
func TestAListingRequiresAMarkerWrittenAfterItsPlaceWasRead(t *testing.T) {
	for _, change := range []string{"create", "resume"} {
		t.Run(change, func(t *testing.T) {
			arguments := filepath.Join(t.TempDir(), "arguments")
			t.Setenv(recordArgumentsVariable, arguments)

			record := newListerRecord(t)
			orphan := ""
			if change == "resume" {
				orphan = record.recordOrphan(t)
			}
			store := heldActiveStore{InventoryListStore: record.backend.Store, once: &sync.Once{}, held: make(chan struct{}), release: make(chan struct{})}
			record.withListerOver(t, store)
			releaseOnce := sync.OnceFunc(func() { close(store.release) })
			t.Cleanup(releaseOnce)

			answered := make(chan reply, 1)
			go func() {
				if change == "create" {
					status, body := record.create(t, "")
					answered <- reply{status, body}
					return
				}
				status, body := record.attempt(t, orphan, "resume")
				answered <- reply{status, body}
			}()
			select {
			case <-store.held:
			case got := <-answered:
				t.Fatalf("%s answered %d %v without reading the active inventory", change, got.status, got.body)
			case <-time.After(15 * time.Second):
				t.Fatalf("%s never read the active inventory", change)
			}

			if status, written := record.serve(http.MethodPost, "/api/v1/storage/work/marker", ""); status != http.StatusOK {
				t.Fatalf("write work's marker: %d %v", status, written)
			}
			if err := os.Remove(filepath.Join(record.work, localfs.MarkerName)); err != nil {
				t.Fatal(err)
			}
			releaseOnce()

			got := receive(t, answered)
			failure, _ := got.body["error"].(map[string]any)
			details, _ := failure["details"].(map[string]any)
			if got.status != http.StatusConflict || failure["code"] != "STORAGE_UNREACHABLE" || details["reason"] != "marker_missing" {
				t.Fatalf("%s after the marker was written and its volume unmounted = %d %v, want 409 STORAGE_UNREACHABLE for a missing marker", change, got.status, got.body)
			}
			if _, err := os.Stat(arguments); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("a child was started for the refused %s: %v", change, err)
			}
			record.assertNotAdmitted(t, orphan)
		})
	}
}

// assertNotAdmitted fails unless work has no inventory, or, for the
// interrupted orphan, has it still interrupted at its first attempt.
func (record *listerRecord) assertNotAdmitted(t *testing.T, orphan string) {
	t.Helper()
	if orphan == "" {
		if page := record.inventoriesOf(t, "storage=work"); page["total"] != 0.0 {
			t.Fatalf("inventories of work after the refused create: %v", page)
		}
		return
	}

	if left := record.inventory(t, orphan); left["status"] != "interrupted" || left["attempt"] != 1.0 {
		t.Fatalf("the inventory after the refused resume reads %v", left)
	}
}
