// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
	"github.com/varveio/varve/internal/wire"
)

func TestHardLinkOwnerMatchesUsage(t *testing.T) {
	record := openV1Record(t)
	id, root := record.inventoryFilesystemID(t)
	for _, path := range []string{"a", "b/c", "b/d"} {
		if err := os.MkdirAll(filepath.Join(root, path), 0o700); err != nil {
			t.Fatal(err)
		}
		request := apiv1.CreatePathRequest{
			Path: path, Tags: wire.Of(map[string]*string{"owner": new(path)}), Refresh: new(false),
		}
		if _, err := record.register(t.Context(), id.String(), request); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []struct{ first, second, data string }{
		{"a/x", "b/c/y", "deep"},
		{"b/c/tie", "b/d/tie", "tie"},
	} {
		if err := os.WriteFile(filepath.Join(root, file.first), []byte(file.data), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(filepath.Join(root, file.first), filepath.Join(root, file.second)); err != nil {
			t.Fatal(err)
		}
	}

	handler := NewAPIHandler(record.backend)
	source := newListingSource(record.backend.Store)
	t.Cleanup(func() { _ = source.Close() })
	source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		if err != nil {
			return nil, err
		}
		return zeroParentAllocation{inventory}, nil
	}
	backend := record.backend
	backend.Service = storage.New(backend.Store, thisMachine("test"), storage.Readers{Usages: source}, nil, nil)
	client, err := apiclient.Local(NewAPIHandler(backend))
	if err != nil {
		t.Fatal(err)
	}
	type totals struct{ files, bytes int64 }
	want := map[string]totals{"a": {}, "b/c": {2, 7}, "b/d": {}, "": {}}
	for _, test := range []struct {
		name      string
		allocated *int64
		rootRow   bool
	}{
		{name: "missing allocation", rootRow: true},
		{name: "positive allocation", allocated: new(int64(4096)), rootRow: true},
		{name: "known zero allocation", allocated: new(int64(0))},
	} {
		dataset := listingWithRootAllocation(t, root, test.allocated)
		t.Run(test.name, func(t *testing.T) {
			if err := record.importInUse(t.Context(), id.String(), dataset); err != nil {
				t.Fatal(err)
			}
			response, err := client.GetUsageWithResponse(t.Context(), id.String(), &apiv1.GetUsageParams{})
			if err != nil {
				t.Fatal(err)
			}
			if response.JSON200 == nil {
				t.Fatalf("usage report = %s", response.Body)
			}

			wantCount := len(want)
			if !test.rootRow {
				wantCount--
			}
			for _, row := range response.JSON200.Registered {
				expected, ok := want[row.Path]
				if !ok || (row.Path == "" && !test.rootRow) || row.Own.FileCount == nil || row.Own.SizeBytes == nil ||
					(totals{*row.Own.FileCount, *row.Own.SizeBytes}) != expected {
					t.Errorf("usage report own for %q = %+v, want %+v from the expected owners", row.Path, row.Own, expected)
				}
				if row.Path == "" && test.rootRow {
					bytes, unmeasured := int64(0), int64(1)
					if test.allocated != nil {
						bytes, unmeasured = *test.allocated, 0
					}
					if row.Own.AllocatedBytes == nil || *row.Own.AllocatedBytes != bytes || row.Own.UnmeasuredEntries != unmeasured {
						t.Errorf("root own = %s, want %d allocated bytes and %d unmeasured entries", asJSON(t, row.Own), bytes, unmeasured)
					}
				}
			}
			if len(response.JSON200.Registered) != wantCount {
				t.Fatalf("usage report registrations = %s, want %d rows", asJSON(t, response.JSON200.Registered), wantCount)
			}
		})
	}

	wired := wiredRecord{handler: handler}
	for _, ancestor := range []string{"", "a"} {
		status, body := wired.call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(
			`{"include":["groups"],"group_by":["owner"],"filter":{"storage_ids":[%q],"under_path":%q}}`, id.String(), ancestor))
		if status != 200 {
			t.Fatalf("groups for %q = %d %v", ancestor, status, body)
		}
		values := body["groups"].(map[string]any)["owner"].(map[string]any)["values"].([]any)
		expectedCount := len(want)
		if ancestor != "" {
			expectedCount = 1
		}
		if len(values) != expectedCount {
			t.Fatalf("groups for %q = %v, want %d groups", ancestor, values, expectedCount)
		}
		for _, item := range values {
			value := item.(map[string]any)
			path, _ := value["value"].(string)
			expected, ok := want[path]
			if !ok || (ancestor != "" && path != ancestor) || value["file_count"] != float64(expected.files) || value["size_bytes"] != float64(expected.bytes) {
				t.Errorf("group %q under %q = %v, want %+v", path, ancestor, value, expected)
			}
		}
	}
}

// zeroParentAllocation models a filesystem whose intermediate directory
// consumes no blocks, so the root's owner has no files or allocated bytes.
type zeroParentAllocation struct{ swathsource.Inventory }

func (inventory zeroParentAllocation) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	return inventory.Inventory.Walk(ctx, request, func(batch listing.WalkBatch) error {
		for index := range batch.Entries {
			if string(batch.Entries[index].Key) == "b/" {
				batch.Entries[index].AllocatedBytes = new(int64)
			}
		}
		return emit(batch)
	})
}

func TestGroupOmitsFilesWithoutLinkIdentity(t *testing.T) {
	device := uint64(7)
	first := measuredEntry("d/a", 4096, &device, 2, 9, false)
	second := measuredEntry("d/z", 4096, &device, 2, 9, false)
	first.Size, second.Size = new(int64(4)), new(int64(4))
	first.Inode, second.Inode = nil, nil

	got := groupLinkFigure(t, first, second)
	if got.Files != 0 || got.SizeBytes != 0 || got.AllocatedBytes == nil || *got.AllocatedBytes != 0 || !got.Truncated || !got.Listed {
		t.Fatalf("group: files %d, bytes %d, blocks %v, truncated %t, listed %t; want an empty, truncated figure",
			got.Files, got.SizeBytes, got.AllocatedBytes, got.Truncated, got.Listed)
	}
}

func TestGroupKeepsMissingFactsFromAnotherName(t *testing.T) {
	device := uint64(7)
	first := measuredEntry("d/a", 4096, &device, 2, 9, false)
	first.Size = new(int64(4))
	second := measuredEntry("d/z", 4096, &device, 2, 9, true)

	got := groupLinkFigure(t, first, second)
	if got.Files != 1 || got.UnsizedFiles != 1 || got.Modified != nil || got.Truncated {
		t.Fatalf("group: files %d, unknown lengths %d, newest %v, truncated %t; want one file with unknown length and newest time",
			got.Files, got.UnsizedFiles, got.Modified, got.Truncated)
	}
}

func groupLinkFigure(t *testing.T, entries ...listing.Entry) *storage.GroupOwn {
	t.Helper()
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	selection := storage.GroupInventory{Paths: []string{"d"}, Matches: []string{"d"}}
	own, err := groupListing(t.Context(), id, selection, reversedInventory{entries: entries}, nil, "", nil, 0, false, false)
	if err != nil {
		t.Fatal(err)
	}
	return own["d"]
}

func TestGroupedQueryReportsMultiNameLimit(t *testing.T) {
	record, id, inventory, _ := multiNameLimitFixture(t)
	wired := wiredRecord{handler: NewAPIHandler(record.backend)}
	status, body := wired.call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(
		`{"include":["groups"],"group_by":["owner"],"filter":{"storage_ids":[%q],"under_path":"empty"}}`, id))
	failure, _ := body["error"].(map[string]any)
	details, _ := failure["details"].(map[string]any)
	if status != 409 || failure["code"] != "INVENTORY_NOT_USABLE" || details["reason"] != "multi_name_limit" ||
		details["storage_id"] != id || details["inventory_id"] != inventory ||
		failure["message"] != "the listing is readable, but this read reached its limit on files with several names" {
		t.Fatalf("grouped query = %d %v", status, body)
	}
}

func TestUsageRoutesReportMultiNameLimit(t *testing.T) {
	record, id, inventory, root := multiNameLimitFixture(t)
	previous := usage.MaxLinkedFiles
	usage.MaxLinkedFiles = 1
	t.Cleanup(func() { usage.MaxLinkedFiles = previous })

	wired := wiredRecord{handler: NewAPIHandler(record.backend)}
	for _, target := range []string{
		"/api/v1/storage/" + id + "/usage",
		"/api/v1/machines/-/usage?path=" + url.QueryEscape(root),
	} {
		status, body := wired.call(t, http.MethodGet, target, "")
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
	id, root := record.inventoryFilesystemID(t)
	writeMachineFiles(t, root, map[string]int{"h/a": 4, "h/b": 6, "note": 1})
	for _, name := range []string{"a", "b"} {
		if err := os.Link(filepath.Join(root, "h", name), filepath.Join(root, "h", name+"-copy")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := record.register(t.Context(), id.String(), apiv1.CreatePathRequest{Path: "empty", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	inventory := record.listInventory(t, id.String())
	if inventory.Status != apiv1.InventoryStatusCompleted || !inventory.InUse {
		t.Fatalf("inventory = %+v, want completed and in use", inventory)
	}

	previous := maxLinkedFiles
	maxLinkedFiles = 1
	t.Cleanup(func() { maxLinkedFiles = previous })
	return record, id.String(), inventory.ID, root
}

// TestGroupRanksByKnownSpaceOnDisk ranks an inventory-backed Filesystem
// path with 8 KiB of known space on disk and one file whose space is
// unknown by those 8 KiB, above a Bucket path of 4 KiB, while its
// allocated_bytes stays null.
func TestGroupRanksByKnownSpaceOnDisk(t *testing.T) {
	device := uint64(7)
	known := measuredEntry("d/known", 8<<10, &device, 1, 1, false)
	unknown := measuredEntry("d/unknown", 0, &device, 1, 2, false)
	unknown.AllocatedBytes = nil
	own := groupLinkFigure(t, known, unknown)
	own.Listed = true

	size := int64(4 << 10)
	members := []storage.GroupMember{
		{StorageID: extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}, Path: "d", Own: own, Values: []*string{new("disk")}},
		{StorageID: extid.StorageID{ID: extid.ID{Type: extid.Bucket}}, Path: "logs", Observation: &storage.ObservationRecord{
			Kind: observation.KindObject, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{SizeBytes: &size},
		}, Values: []*string{new("bucket")}},
	}
	group, err := storage.GroupPaths(members, 0, storage.GroupSortAllocatedBytes, 1)
	if err != nil {
		t.Fatal(err)
	}
	// The value's space on disk is the known part, and the entry without
	// one is counted as left out ("A sum of what is known" in
	// api/v1/spec/api/schemas/Measure.md).
	if first := group.Values[0]; *first.Value != "disk" || first.AllocatedBytes == nil || *first.AllocatedBytes != 8<<10 || first.UnmeasuredEntries != 1 {
		t.Fatalf("first value %s with allocated_bytes %v and %d unmeasured, want disk with 8 KiB known and 1 unmeasured", *first.Value, first.AllocatedBytes, first.UnmeasuredEntries)
	}
}
