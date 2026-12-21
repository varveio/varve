// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// listedFilters is the coverage.filters the manifest in folder records.
func listedFilters(t *testing.T, folder string) []string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(folder, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Extensions struct {
			Swath struct {
				Coverage struct {
					Filters []struct {
						Filter string `json:"filter"`
					} `json:"filters"`
				} `json:"coverage"`
			} `json:"swath"`
		} `json:"extensions"`
	}
	if err := json.Unmarshal(content, &manifest); err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, filter := range manifest.Extensions.Swath.Coverage.Filters {
		names = append(names, filter.Filter)
	}
	return names
}

// listOnce requests an inventory of the record's Filesystem work through
// the production backend and returns it once it has settled completed.
func listOnce(t *testing.T, record *listerRecord) map[string]any {
	t.Helper()
	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}

	id := answer["inventory"].(map[string]any)["id"].(string)
	ended := record.waitFor(t, id, "completed", "failed", "interrupted", "canceled")
	if ended["status"] != "completed" || ended["result"] == nil {
		t.Fatalf("ended = %v", ended)
	}
	return ended
}

// TestManagedListingKeptToOneFilesystemThatMetNoOtherIsFull lists a tree
// on one device, with the record's home outside it, through the lister of
// the production backend: swath keeps the listing to its root's
// filesystem, it reads every entry and meets the top of no other mount, so
// it settles full.
func TestManagedListingKeptToOneFilesystemThatMetNoOtherIsFull(t *testing.T) {
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "data", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "data", "sub", "b.txt"), []byte("bbb"), 0o644); err != nil {
		t.Fatal(err)
	}
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), work)

	ended := listOnce(t, record)
	if filters := listedFilters(t, ended["location"].(string)); len(filters) != 1 || filters[0] != "one_file_system" {
		t.Fatalf("the listing's filters = %v, want one_file_system alone", filters)
	}
	if coverage := ended["result"].(map[string]any)["coverage"]; coverage != "full" {
		t.Fatalf("coverage = %v, want full", coverage)
	}
}

// TestManagedListingThatMetAnotherMountIsFull verifies the row verdict
// and the allocation tally used to settle a managed listing.
func TestManagedListingThatMetAnotherMountIsFull(t *testing.T) {
	rows := inventoryRowsWithBoundary()
	incomplete, err := swathlist.ListedFilesystemShortfall(t.Context(), rows, 3, nil)
	if err != nil || incomplete {
		t.Fatalf("managed listing with a verified boundary: shortfall = %t, error = %v", incomplete, err)
	}

	scope := &swathlist.FilesystemRows{RootDevice: new(listedDevice)}
	figures, err := tallyWalk(t.Context(), rows, true, 3, nil, 1, scope, maxLinkedFiles)
	if err != nil || !figures.whole || figures.entries != 3 || figures.files != 1 ||
		figures.allocated == nil || *figures.allocated != 8192 {
		t.Fatalf("boundary row must count for validation and contribute zero bytes: %+v, %v", figures, err)
	}

	coverage := reader.Coverage{
		Complete: new(true), StopReason: new("end_of_scope"), Unreadable: new(int64(0)),
		Exclusions: []string{}, Filters: []reader.Filter{{Filter: "one_file_system"}},
	}
	source := inventorySource{kind: "local"}
	if full, unread, err := listingCoverage(t.Context(), coverage, figures, source, true, false, nil); err != nil || !full || unread != nil {
		t.Fatalf("managed listing with a verified boundary: full = %t, unread = %v", full, unread)
	}

	coverage.Complete, coverage.Unreadable = new(false), new(int64(1))
	if full, unread, err := listingCoverage(t.Context(), coverage, figures, source, true, false, nil); err != nil || full || unread == nil || *unread != 1 {
		t.Fatalf("managed listing with a verified boundary and one unread entry: full = %t, unread = %v", full, unread)
	}
}

// inventoryRowsWithBoundary has a nonempty local directory and a verified
// mount top with nonzero allocated blocks.
func inventoryRowsWithBoundary() rootRows {
	boundary := dirRow("data/mount/")
	boundary.Device = new(listedDevice + 1)
	return rootRows{listedRows{dirRow("data/"), fileRow("data/f", 2, settleOld), boundary}}
}

func TestInventoryVersionRecountWithOnlyEmptyDirectories(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), root)
	listed := listOnce(t, record)
	opened, release, err := openImportListing(t.Context(), listed["location"].(string), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	source, err := filesystemInventorySource((&url.URL{Scheme: "file", Path: root}).String())
	if err != nil {
		t.Fatal(err)
	}
	measure := versionMeasure{capture: &versionCapture{source: source}, next: opened.dataset, metadata: opened.dataset.Metadata()}
	var figures versionFigures
	if err := measure.walkTotals(t.Context(), &figures); err != nil {
		t.Fatal(err)
	}
	if figures.coverage != storage.InventoryCoverageFull {
		t.Fatalf("inventory version recount with the root on disk = %s, want full", figures.coverage)
	}
}
