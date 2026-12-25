// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingread

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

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
	listed := record.ListOnce(t)
	opened, release, err := openFolderImport(t.Context(), listed["location"].(string), seekparquet.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	source, err := filesystemInventorySource((&url.URL{Scheme: "file", Path: root}).String(), true)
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

// TestInventoryVersionRecountOfADiskElsewhereOpensNoRoot recounts, as a
// version of a listing of a disk of another machine, a listing whose rows
// give no device for its root: the root's path names nothing of that disk
// here, so it is not opened, and the recount judges without it.
func TestInventoryVersionRecountOfADiskElsewhereOpensNoRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), root)
	listed := record.ListOnce(t)
	opened, release, err := openFolderImport(t.Context(), listed["location"].(string), seekparquet.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	source, err := filesystemInventorySource((&url.URL{Scheme: "file", Path: root}).String(), true)
	if err != nil {
		t.Fatal(err)
	}
	savedProbe := rootVolumeProbe
	t.Cleanup(func() { rootVolumeProbe = savedProbe })
	opens := 0
	rootVolumeProbe.device = func(opened *os.File) (uint64, bool) {
		opens++
		return savedProbe.device(opened)
	}
	volume := storage.VolumeID{}
	capture := &versionCapture{source: source, handle: storage.InventoryHandleRecord{VolumeID: &volume}, elsewhere: true}
	measure := versionMeasure{capture: capture, next: opened.dataset, metadata: opened.dataset.Metadata()}
	var figures versionFigures
	if err := measure.walkTotals(t.Context(), &figures); err != nil {
		t.Fatal(err)
	}
	if opens != 0 {
		t.Fatalf("the recount opened the root %d times, want none", opens)
	}
}
