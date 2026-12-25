// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

func linkedDirectoryPage(t *testing.T, filesBefore, limit int) apiv1.EntryPage {
	t.Helper()
	record := openV1Record(t)
	id, root := record.InventoryFilesystemID(t)
	files := map[string]int{"x/a": 1, "y/b": 1}
	for i := range filesBefore {
		files[fmt.Sprintf("f%03d", i)] = 1
	}
	swathtest.WriteMachineFiles(t, root, files)
	for _, name := range []string{"x/a", "y/b"} {
		path := filepath.Join(root, name)
		if err := os.Link(path, path+"-copy"); err != nil {
			t.Fatal(err)
		}
	}
	if got := record.ListInventory(t, id.String()); !got.InUse {
		t.Fatal(got)
	}
	record.limits.SetLinkedFiles(1)
	page, err := record.Entries(t.Context(), id.String(), apiv1.ListEntriesParams{Limit: &limit})
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestOffPageDirectoryDoesNotUseHardLinkLimit(t *testing.T) {
	page := linkedDirectoryPage(t, 0, 1)
	if len(page.Items) != 1 || page.Items[0].DisplayName != "x" || page.Items[0].Subtree == nil || page.Items[0].Subtree.FileCount != 1 || len(page.Warnings) != 0 {
		t.Fatalf("want x with its one-file subtree and no warning, got %+v, warnings %+v", page.Items, page.Warnings)
	}
}

func TestPageHardLinkLimitSpansReaderBatches(t *testing.T) {
	page := linkedDirectoryPage(t, 199, 201)
	if len(page.Items) != 201 {
		t.Fatal(len(page.Items))
	}
	for i, name := range []string{"x", "y"} {
		if item := page.Items[199+i]; item.DisplayName != name || item.Subtree != nil {
			t.Errorf("want %s with null subtree, got %+v", name, item)
		}
	}
	if !slices.Equal(page.Warnings, []apiv1.EntryWarning{{Code: "multi_name_limit", Count: 2}}) {
		t.Errorf("want multi_name_limit count 2, got %+v", page.Warnings)
	}
}

type walkCountingInventory struct {
	swathsource.Inventory
	walks *[]string
}

func (inv walkCountingInventory) Walk(ctx context.Context, req listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	*inv.walks = append(*inv.walks, string(req.Prefix))
	return inv.Inventory.Walk(ctx, req, emit)
}

func TestInventoryNamePageWalksOnlySelectedDirectories(t *testing.T) {
	h := newBrowseHarness(t)
	id, root := h.record.InventoryFilesystemID(t)
	seedGroupInventory(t, h.record.backend, id, swathtest.LocalAt(t, swathtest.LocalEntries, root))
	var walks []string
	listingread.SetOpenInventoryForTest(h.source, func(ds *reader.Dataset) (swathsource.Inventory, error) {
		inv, err := swathsource.OpenInventory(ds)
		return walkCountingInventory{inv, &walks}, err
	})
	page, err := h.inventories.ListEntries(t.Context(), id, "", explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[1].Kind != explore.EntryKindDirectory {
		t.Fatal(page)
	}
	if want := []string{string(page.Items[1].Key) + "/"}; !slices.Equal(walks, want) {
		t.Fatalf("directory-total walks = %q, want %q", walks, want)
	}
}

type rootScanCountingInventory struct {
	swathsource.Inventory
	scans *int
}

func (inv rootScanCountingInventory) Page(ctx context.Context, req listing.PageRequest) (listing.Page, error) {
	// InventoryRootDevice starts with an unscoped 1,000-row page.
	if len(req.Prefix) == 0 && req.Token == "" && req.Limit == 1000 {
		(*inv.scans)++
	}
	return inv.Inventory.Page(ctx, req)
}

func TestInventoryContinuationReusesUnknownRootDevice(t *testing.T) {
	h := newBrowseHarness(t)
	id, root := h.record.InventoryFilesystemID(t)
	for i := range 6 {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("dir%04d", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if got := h.record.ListInventory(t, id.String()); !got.InUse {
		t.Fatal(got)
	}

	service := teststorage.NewExplore(h.record.store, explore.Readers{Buckets: h.source}, nil)
	var scans int
	listingread.SetOpenInventoryForTest(h.source, func(ds *reader.Dataset) (swathsource.Inventory, error) {
		inv, err := swathsource.OpenInventory(ds)
		return rootScanCountingInventory{inv, &scans}, err
	})
	req := explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 3}
	first, err := service.ListEntries(t.Context(), id, "", req)
	if err != nil || len(first.Items) != 3 || first.NextCursor == nil || scans == 0 {
		t.Fatalf("first page = %+v, err = %v, root-device scans = %d", first, err, scans)
	}
	firstScans := scans

	req.Cursor = first.NextCursor
	second, err := service.ListEntries(t.Context(), id, "", req)
	if err != nil || len(second.Items) != 3 || string(second.Items[0].Key) != "dir0003" {
		t.Fatalf("second page = %+v, err = %v", second, err)
	}
	if added := scans - firstScans; added != 0 {
		t.Fatalf("second page performed %d new root-device scans, want 0", added)
	}
	if firstScans != 1 {
		t.Errorf("first page performed %d root-device scans, want 1", firstScans)
	}
}
