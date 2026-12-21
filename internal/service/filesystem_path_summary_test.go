// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
)

func TestFilesystemPathPatterns(t *testing.T) {
	record := openV1Record(t)
	disk := record.addFilesystem(t, t.TempDir())
	dir := func(key string, device uint64) listing.Entry {
		return listing.Entry{Key: []byte(key), Kind: listing.KindDir, Device: &device, AllocatedBytes: new(int64(4096))}
	}
	file := func(key string, length int64, inode uint64) listing.Entry {
		row := listing.Entry{Key: []byte(key), Kind: listing.KindFile, Size: &length, Links: new(uint32(1)), AllocatedBytes: new(int64(4096))}
		if inode != 0 {
			row.Links, row.Inode, row.Device = new(uint32(2)), &inode, new(uint64(1))
		}
		return row
	}
	rows := []listing.Entry{
		file("a-outside.dat", 7, 1),
		dir("runs/", 1), file("runs/README.md", 7, 1),
		dir("runs/empty/", 1),
		dir("runs/identity/", 1),
		{Key: []byte("runs/identity/missing-count"), Kind: listing.KindFile, Size: new(int64(100))},
		{Key: []byte("runs/identity/missing-pair"), Kind: listing.KindFile, Size: new(int64(100)), Links: new(uint32(2)), Inode: new(uint64(8))},
		{Key: []byte("runs/identity/zero-count"), Kind: listing.KindFile, Size: new(int64(100)), Links: new(uint32(0))},
		dir("runs/mount/", 2), file("runs/mount/hidden.txt", 900, 2),
		dir("runs/plain/", 1), file("runs/plain/lone.txt", 2, 0),
		dir("runs/raw/", 1),
		file("runs/raw/run-01.bin", 7, 1),
		file("runs/raw/run-02.bin", 11, 3), file("runs/raw/run-03.bin", 11, 4),
		file("runs/raw/run-04.bin", 11, 0), file("runs/raw/run-05.bin", 11, 0),
		file("runs/raw/run-06.bin", 11, 0), file("runs/raw/run-07.bin", 11, 0),
		file("runs/raw/run-08.bin", 11, 3),
		{Key: []byte("runs/raw/symlink"), Kind: listing.KindSymlink, LinkTarget: []byte("../README.md")},
		{Key: []byte("runs/unknown-device/"), Kind: listing.KindDir},
		file("runs/unknown-device/hidden.txt", 100, 0),
		dir("runs/unread/", 1), {Key: []byte("runs/unread/blocked"), Kind: listing.KindUnknown},
		dir("unknown-size/", 1), {Key: []byte("unknown-size/item"), Kind: listing.KindFile, Links: new(uint32(1))},
	}
	path := oneFilesystemListing(t, filesystemSettings(t, disk).Path)
	inventoryID := attachSummaryFixture(t, record, disk, path)
	source := newListingReads(record.store, "")
	t.Cleanup(func() { _ = source.Close() })
	source.openInventory = func(*reader.Dataset) (swathsource.Inventory, error) {
		return reversedInventory{entries: rows}, nil
	}

	backend := record.backend
	backend.Service = teststorage.New(record.store, storage.Machine{}, storage.Readers{Usages: source}, nil, nil)
	client := v1Over(t, backend, record.home).client

	describe := func(t *testing.T, scope string) *apiv1.PathPatterns {
		t.Helper()
		got, err := client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{Path: &scope})
		if err != nil {
			t.Fatalf("summary %q: %v", scope, err)
		}
		if got.JSON200 == nil || (got.JSON200.InventoryID == nil || *got.JSON200.InventoryID != inventoryID) {
			t.Fatalf("summary %q: %s", scope, got.Body)
		}
		return got.JSON200
	}

	t.Run("first name and exact partition", func(t *testing.T) {
		result := describe(t, "runs/raw")
		var count, length int64
		for _, row := range result.Rows {
			if row.Matched.FileCount == nil {
				t.Fatal("matched file count is null")
			}
			count += *row.Matched.FileCount
			length += *row.Matched.SizeBytes
			if slices.Contains(row.Examples, "run-08.bin") {
				t.Fatal("a later alias became an example")
			}
		}
		if len(result.Rows) != 1 || result.Rows[0].Pattern != "run-{1}.bin" || result.Subtree.FileCount == nil || *result.Subtree.FileCount != 7 || *result.Subtree.SizeBytes != 73 ||
			result.Outside.FileCount == nil || *result.Subtree.FileCount != count+*result.Outside.FileCount || *result.Subtree.SizeBytes != length+*result.Outside.SizeBytes {
			t.Fatalf("raw partition has rows %d/%d, outside %+v, subtree %+v", count, length, result.Outside, result.Subtree)
		}

		field := result.Rows[0].Fields[0]
		if field.Max == nil || *field.Max != "07" {
			t.Fatalf("credited field maximum = %+v", field.Max)
		}

		parent := describe(t, "runs")
		if parent.Subtree.FileCount == nil || *parent.Subtree.FileCount != 8 || *parent.Subtree.SizeBytes != 75 || parent.Subtree.AllocatedBytes == nil || *parent.Subtree.AllocatedBytes != (8+6)*4096 ||
			parent.LargestFiles[0].AllocatedBytes == nil || *parent.LargestFiles[0].AllocatedBytes != 4096 || *parent.LargestFiles[0].SizeBytes != 7 ||
			len(parent.Rows) != 1 || parent.Rows[0].Matched.FileCount == nil || *parent.Rows[0].Matched.FileCount != 6 || *parent.Rows[0].Matched.SizeBytes != 66 ||
			parent.Covered.FileCount == nil || *parent.Covered.FileCount != 6 || *parent.Covered.SizeBytes != 66 || parent.Outside.FileCount == nil || *parent.Outside.FileCount != 2 || *parent.Outside.SizeBytes != 9 ||
			!slices.ContainsFunc(parent.OutsideExamples, func(file apiv1.PathPatternFile) bool { return file.Path != nil && *file.Path == "README.md" }) {
			t.Fatalf("parent subtree = %+v, outside = %+v", parent.Subtree, parent.OutsideExamples)
		}
	})

	// A folder's own blocks are counted as getUsage counts them: those of
	// a verified mount are 0, and those of a folder of unknown device
	// unknown (-1 for a null allocated_bytes).
	for _, tc := range []struct {
		scope                    string
		count, length, allocated int64
		coverage                 apiv1.Coverage
	}{
		{"runs/plain", 1, 2, 8192, apiv1.CoverageFull},
		{"runs/empty", 0, 0, 4096, apiv1.CoverageFull},
		{"runs/identity", 0, 0, 4096, apiv1.CoverageTruncated},
		{"runs/mount", 0, 0, 0, apiv1.CoverageFull},
		{"runs/mount/below", 0, 0, 0, apiv1.CoverageTruncated},
		{"runs/unknown-device", 0, 0, -1, apiv1.CoverageTruncated},
		{"runs/unread", 0, 0, 4096, apiv1.CoverageTruncated},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			result := describe(t, tc.scope)
			allocated := int64(-1)
			if result.Subtree.AllocatedBytes != nil {
				allocated = *result.Subtree.AllocatedBytes
			}
			if result.Subtree.FileCount == nil || *result.Subtree.FileCount != tc.count || result.Subtree.SizeBytes == nil || *result.Subtree.SizeBytes != tc.length ||
				result.Coverage != tc.coverage || allocated != tc.allocated || len(result.Rows) != 0 || *result.Abstained != (tc.count < 2) {
				t.Fatalf("summary %q = %+v, coverage %s", tc.scope, result.Subtree, result.Coverage)
			}
			if tc.scope == "runs/unread" && (result.UnreadEntriesOnly == nil || *result.UnreadEntriesOnly != 1) {
				t.Fatalf("unread-only coverage count = %v", result.UnreadEntriesOnly)
			}
		})
	}

	t.Run("no recorded size", func(t *testing.T) {
		result := describe(t, "unknown-size")
		if got := result.Subtree; got.FileCount == nil || *got.FileCount != 1 || got.SizeBytes != nil || got.UnsizedFiles != 1 || got.AllocatedBytes == nil || *got.AllocatedBytes != 4096 || got.UnmeasuredEntries != 1 {
			t.Fatalf("summary of a file of no recorded size = %+v", got)
		}
	})

	t.Run("unknown length", func(t *testing.T) {
		result := describe(t, "unknown-size")
		if result.Subtree.FileCount == nil || *result.Subtree.FileCount != 1 || result.Subtree.SizeBytes != nil || result.Outside.SizeBytes != nil {
			t.Fatalf("unknown length: subtree %+v, outside %+v", result.Subtree, result.Outside)
		}
	})

	t.Run("identity cap", func(t *testing.T) {
		limit := source.limits().linkedFiles
		t.Cleanup(func() { source.limits().linkedFiles = limit })
		source.limits().linkedFiles = 3
		describe(t, "runs/raw")
		source.limits().linkedFiles = 2
		response, err := client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{Path: new("runs/raw")})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable ||
			refusal.Details()["reason"] != "multi_name_limit" || refusal.Details()["storage_id"] != disk.ID ||
			refusal.Details()["inventory_id"] != inventoryID || response != nil {
			t.Fatalf("above cap: response %v, error %v", response, err)
		}
	})

	t.Run("row limit", func(t *testing.T) {
		limit := source.limits().summaryRows
		t.Cleanup(func() { source.limits().summaryRows = limit })
		// runs/raw is ten entries: its own row, eight files and a link,
		// counted as the time limit counts them.
		source.limits().summaryRows = 10
		describe(t, "runs/raw")
		source.limits().summaryRows = 9
		response, err := client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{Path: new("runs/raw")})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodePathPatternsReadLimit ||
			refusal.Details()["entries_read"] != float64(10) || refusal.Details()["limit_entries"] != float64(9) || response != nil {
			t.Fatalf("above the row limit: response %v, error %v", response, err)
		}
	})

	t.Run("names alone", func(t *testing.T) {
		path := localDatasetAt(t, localNamesFixture, filesystemSettings(t, disk).Path)
		editManifest(t, path, func(manifest map[string]any) {
			swathExtension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
		})
		attachSummaryFixture(t, record, disk, path)
		_, err := client.GetPathPatternsWithResponse(t.Context(), disk.ID, nil)
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeNotImplemented ||
			refusal.Details()["kind"] != "filesystem" || refusal.Details()["storage_id"] != disk.ID ||
			!strings.Contains(refusal.Error(), "listing of names alone") {
			t.Fatalf("names-only summary: %v", err)
		}
	})
}

// TestPathPatternTotalsAreUsage reads one listing for getPathPatterns and
// getUsage. The summary's subtree, direct and folders are getUsage's: the
// folders' own blocks are in them, and a file with a name in each of two
// sibling folders counts once at the path and once in each folder. A
// folder whose one name the path's first name claims, an empty folder and
// a symbolic link are measured too, and the coverage of both is full.
func TestPathPatternTotalsAreUsage(t *testing.T) {
	entry := func(key string, links uint32, inode uint64) listing.Entry {
		row := listing.Entry{Key: []byte(key), Kind: listing.KindFile, Size: new(int64(10)), AllocatedBytes: new(int64(4096)), Links: &links, Device: new(uint64(1)), Inode: &inode}
		if strings.HasSuffix(key, "/") {
			row.Kind, row.Size, row.Links = listing.KindDir, nil, nil
		}
		return row
	}
	link := entry("top/link", 1, 14)
	link.Kind = listing.KindSymlink
	client, disk := listingClient(t, []listing.Entry{
		entry("top/", 0, 10), link, entry("top/note.txt", 1, 1),
		entry("top/a/", 0, 11), entry("top/a/f.bin", 2, 2), entry("top/a/g.bin", 1, 3),
		entry("top/b/", 0, 12), entry("top/b/deep/", 0, 13), entry("top/b/deep/h.bin", 1, 4), entry("top/b/f.bin", 2, 2),
		entry("top/c/", 0, 15), entry("top/e/", 0, 16), entry("top/e/f.bin", 2, 2),
	})

	figure := func(m apiv1.Measure) string {
		return fmt.Sprintf("%d files, %d B, %d B on disk, %d unmeasured", *m.FileCount, *m.SizeBytes, *m.AllocatedBytes, m.UnmeasuredEntries)
	}
	patterns, err := client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{Path: new("top")})
	if err != nil || patterns.JSON200 == nil {
		t.Fatalf("path patterns: %v %s", err, patterns.Body)
	}
	usage, err := client.GetUsageWithResponse(t.Context(), disk.ID, &apiv1.GetUsageParams{Path: new("top")})
	if err != nil || usage.JSON200 == nil {
		t.Fatalf("usage: %v %s", err, usage.Body)
	}
	summary, du := patterns.JSON200, usage.JSON200
	if summary.Coverage != apiv1.CoverageFull || du.Coverage != apiv1.CoverageFull {
		t.Errorf("coverage = %s, du's = %s, want full", summary.Coverage, du.Coverage)
	}
	if got, want := figure(summary.Subtree), figure(du.Subtree); got != want || want != "4 files, 40 B, 45056 B on disk, 0 unmeasured" {
		t.Errorf("subtree = %s, du's = %s", got, want)
	}
	direct := apiv1.Measure{FileCount: du.Direct.FileCount, SizeBytes: du.Direct.SizeBytes, AllocatedBytes: du.Direct.AllocatedBytes}
	if got, want := figure(summary.Direct), figure(direct); got != want {
		t.Errorf("direct = %s, du's = %s", got, want)
	}
	if summary.OtherEntries == nil || figure(*summary.OtherEntries) != "0 files, 0 B, 28672 B on disk, 0 unmeasured" {
		t.Errorf("other entries = %+v, want the six folders' and the link's blocks", summary.OtherEntries)
	}
	if len(summary.ImmediateFolders) != len(du.Children) || len(du.Children) != 4 {
		t.Fatalf("folders = %+v, du's children = %+v", summary.ImmediateFolders, du.Children)
	}
	for _, child := range du.Children {
		at := slices.IndexFunc(summary.ImmediateFolders, func(folder apiv1.PathPatternFolder) bool { return "top/"+folder.Name == *child.Path })
		if at < 0 {
			t.Fatalf("folder %s is not in the summary", *child.Path)
		}
		if got, want := figure(summary.ImmediateFolders[at].Subtree), figure(child.Subtree); got != want {
			t.Errorf("folder %s = %s, du's = %s", *child.Path, got, want)
		}
	}
}

// TestPathPatternsLeaveOutUnidentifiedLink leaves out a symbolic link whose
// number of names the listing does not record, and keeps full coverage:
// only a file left out truncates the summary.
func TestPathPatternsLeaveOutUnidentifiedLink(t *testing.T) {
	client, disk := listingClient(t, []listing.Entry{
		{Key: []byte("top/"), Kind: listing.KindDir, Device: new(uint64(1))},
		{Key: []byte("top/note.txt"), Kind: listing.KindFile, Size: new(int64(10)), AllocatedBytes: new(int64(4096)), Links: new(uint32(1))},
		{Key: []byte("top/ghost"), Kind: listing.KindSymlink, Size: new(int64(5))},
	})
	patterns, err := client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{Path: new("top")})
	if err != nil || patterns.JSON200 == nil {
		t.Fatalf("path patterns: %v %s", err, patterns.Body)
	}
	if got := patterns.JSON200; got.Coverage != apiv1.CoverageFull || *got.Subtree.FileCount != 1 {
		t.Errorf("coverage = %s, files = %d: want full coverage of the one file", got.Coverage, *got.Subtree.FileCount)
	}
}

// TestPathPatternsTallyMultiNameLimit refuses, as getUsage does, a read
// whose tally reaches its limit on files with several names before the
// summary's own count of files does: a symbolic link with two names is the
// first, and the file after it the one past the limit.
func TestPathPatternsTallyMultiNameLimit(t *testing.T) {
	previous := usage.MaxLinkedFiles
	usage.MaxLinkedFiles = 1
	t.Cleanup(func() { usage.MaxLinkedFiles = previous })
	client, disk := listingClient(t, []listing.Entry{
		{Key: []byte("top/"), Kind: listing.KindDir, Device: new(uint64(1))},
		{Key: []byte("top/a-link"), Kind: listing.KindSymlink, Size: new(int64(5)), Links: new(uint32(2)), Device: new(uint64(1)), Inode: new(uint64(5))},
		{Key: []byte("top/f"), Kind: listing.KindFile, Size: new(int64(10)), AllocatedBytes: new(int64(4096)), Links: new(uint32(2)), Device: new(uint64(1)), Inode: new(uint64(6))},
	})
	_, err := client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{Path: new("top")})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || refusal.Details()["reason"] != "multi_name_limit" {
		t.Fatalf("path patterns = %v, want INVENTORY_NOT_USABLE for multi_name_limit", err)
	}
}

// listingClient serves rows as the listing of a Filesystem's attached
// inventory, and returns a client of the record and the Filesystem.
func listingClient(t *testing.T, rows []listing.Entry) (*apiv1.ClientWithResponses, apiv1.Storage) {
	t.Helper()
	record := openV1Record(t)
	disk := record.addFilesystem(t, t.TempDir())
	attachSummaryFixture(t, record, disk, oneFilesystemListing(t, filesystemSettings(t, disk).Path))
	source := newListingReads(record.store, "")
	t.Cleanup(func() { _ = source.Close() })
	source.openInventory = func(*reader.Dataset) (swathsource.Inventory, error) {
		return reversedInventory{entries: rows}, nil
	}
	backend := record.backend
	backend.Service = teststorage.New(record.store, storage.Machine{}, storage.Readers{Usages: source}, nil, nil)
	return v1Over(t, backend, record.home).client, disk
}

// Attach a verified synthetic listing with explicit recorded coverage so
// the test can distinguish summary omissions from inventory omissions.
func attachSummaryFixture(t *testing.T, record *v1Record, disk apiv1.Storage, path string) string {
	t.Helper()
	ctx := t.Context()
	id := storageIDOf(t, disk)
	binding, err := record.store.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := checkInventory(ctx, binding, path)
	if err != nil {
		t.Fatal(err)
	}

	when := handle.PublishedAt
	inventoryID, err := extid.NewPayload(time.Now(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = record.store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID: inventoryID, StorageID: id, Location: path, Snapshot: handle.Snapshot, ImportedAt: when,
		Result: storage.InventoryResult{
			Coverage: storage.InventoryCoverageFull, ListingFinishedAt: when, ManifestSHA256: handle.ManifestSHA256,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	handle.AttachedAt, handle.InventoryID = when, &inventoryID
	if _, err := record.store.AttachInventoryHandle(ctx, id, handle, nil); err != nil {
		t.Fatal(err)
	}
	return extid.NewInventoryID(inventoryID).String()
}

func TestFilesystemSummaryDeadlineDiscoveryProgress(t *testing.T) {
	record := openV1Record(t)
	disk := record.addFilesystem(t, t.TempDir())
	attachSummaryFixture(t, record, disk, oneFilesystemListing(t, filesystemSettings(t, disk).Path))
	source := newListingReads(record.store, "")
	t.Cleanup(func() { _ = source.Close() })
	service := teststorage.New(record.store, storage.Machine{}, storage.Readers{Usages: source}, nil, nil)
	id := storageIDOf(t, disk)

	for _, tc := range []struct {
		name     string
		holdWalk bool
		entries  int64
	}{
		{"after one root page", false, 2},
		{"cold cache before the walk catches up", true, 4},
		{"warm cache before the walk catches up", true, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			held := make(chan struct{})
			source.openInventory = func(*reader.Dataset) (swathsource.Inventory, error) {
				return heldRootDiscovery{held: held, holdWalk: tc.holdWalk}, nil
			}

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err := service.PathPatterns(ctx, id, "", storage.PatternsRequest{})
			select {
			case <-held:
			default:
				t.Fatal("the inventory reader never reached the hold")
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("summary error = %v, want deadline exceeded", err)
			}
			var stopped *pathshape.Stopped
			var entries int64
			if errors.As(err, &stopped) {
				entries = stopped.Entries
			}
			if entries != tc.entries {
				t.Fatalf("entries_read = %d, want %d", entries, tc.entries)
			}
		})
	}
}

// TestFilesystemSummaryRowLimitDuringDiscovery refuses a cold root-device
// read as soon as it has counted more rows than the limit, before it asks
// for the second root page, which would block until the deadline.
func TestFilesystemSummaryRowLimitDuringDiscovery(t *testing.T) {
	record := openV1Record(t)
	disk := record.addFilesystem(t, t.TempDir())
	attachSummaryFixture(t, record, disk, oneFilesystemListing(t, filesystemSettings(t, disk).Path))
	source := newListingReads(record.store, "")
	t.Cleanup(func() { _ = source.Close() })
	source.limits().summaryRows = 1
	held := make(chan struct{})
	source.openInventory = func(*reader.Dataset) (swathsource.Inventory, error) {
		return heldRootDiscovery{held: held}, nil
	}
	service := teststorage.New(record.store, storage.Machine{}, storage.Readers{Usages: source}, nil, nil)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := service.PathPatterns(ctx, storageIDOf(t, disk), "", storage.PatternsRequest{})
	select {
	case <-held:
		t.Fatal("discovery asked for the second root page")
	default:
	}
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodePathPatternsReadLimit ||
		refusal.Details()["entries_read"] != int64(2) || refusal.Details()["limit_entries"] != int64(1) {
		t.Fatalf("summary error = %v, want PATH_PATTERNS_READ_LIMIT with entries_read 2, limit_entries 1", err)
	}
}

// TestPathPatternsRefusesARecordedCountUnread summarizes the root of a
// listing, and a registered path read from it, with the row limit one below
// the files the record counts there: each is PATH_PATTERNS_READ_LIMIT with
// entries_read 0 and the count, answered before the listing is opened. The
// listing's files are removed first and its reader counts every open.
func TestPathPatternsRefusesARecordedCountUnread(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	listing := refreshableDatasetAt(t, localFixture, root)
	record := openV1Record(t)
	disk := record.addFilesystem(t, root)
	id := storageIDOf(t, disk)
	if _, err := record.register(ctx, disk.ID, apiv1.CreatePathRequest{Path: "dir", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	seedGroupInventory(t, record.backend, id, listing)
	refreshPaths(ctx, t, record, id, from(storage.EntrySourceInventory), "dir")
	resource, err := record.getStorage(ctx, disk.ID)
	if err != nil || resource.InventoryID == nil {
		t.Fatalf("storage = (%+v, %v), want an inventory in use", resource, err)
	}
	inventory, err := record.inventory(ctx, *resource.InventoryID)
	if err != nil || inventory.Result == nil {
		t.Fatalf("inventory = (%+v, %v), want its result", inventory, err)
	}
	if err := os.RemoveAll(listing); err != nil {
		t.Fatal(err)
	}

	source := newListingReads(record.store, "")
	t.Cleanup(func() { _ = source.Close() })
	var opened int
	source.openInventory = func(*reader.Dataset) (swathsource.Inventory, error) {
		opened++
		return nil, errors.New("the listing reader was opened")
	}
	service := teststorage.New(record.store, storage.Machine{}, storage.Readers{Usages: source}, nil, nil)
	for _, recorded := range []struct {
		path  string
		files int64
	}{{"", inventory.Result.FileCount}, {"dir", 2}} {
		path, files := recorded.path, recorded.files
		source.limits().summaryRows = files - 1
		_, err := service.PathPatterns(ctx, id, path, storage.PatternsRequest{})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodePathPatternsReadLimit || refusal.Details()["entries_read"] != int64(0) ||
			refusal.Details()["limit_entries"] != files-1 || refusal.Details()["file_count"] != files {
			t.Fatalf("summary of %q = %v, want PATH_PATTERNS_READ_LIMIT with entries_read 0, limit_entries %d, file_count %d", path, err, files-1, files)
		}
	}
	if opened != 0 {
		t.Fatalf("the listing reader was opened %d times, want none", opened)
	}
}

type heldRootDiscovery struct {
	reversedInventory
	held     chan struct{}
	holdWalk bool
}

func (inventory heldRootDiscovery) Page(ctx context.Context, request listing.PageRequest) (listing.Page, error) {
	if inventory.holdWalk {
		if len(request.Prefix) > 0 {
			return listing.Page{Entries: []listing.Entry{{Key: []byte("a/first.dat"), Kind: listing.KindFile}}}, nil
		}
		return listing.Page{Entries: []listing.Entry{
			{Key: []byte("a/"), Kind: listing.KindDir, Device: new(uint64(1))},
			{Key: []byte("y/"), Kind: listing.KindDir}, // Implied by a later row.
			{Key: []byte("z.dat"), Kind: listing.KindFile},
		}}, nil
	}

	if request.Token == "" {
		return listing.Page{
			Entries: []listing.Entry{
				{Key: []byte("a.dat"), Kind: listing.KindFile},
				{Key: []byte("b.dat"), Kind: listing.KindFile},
			},
			Next: "second-page",
		}, nil
	}

	close(inventory.held)
	<-ctx.Done()
	return listing.Page{}, ctx.Err()
}

func (inventory heldRootDiscovery) Walk(ctx context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	err := emit(listing.WalkBatch{Entries: []listing.Entry{
		{Key: []byte("a/"), Kind: listing.KindDir, Device: new(uint64(1))},
		{Key: []byte("a/first.dat"), Kind: listing.KindFile},
		{Key: []byte("a/second.dat"), Kind: listing.KindFile},
	}})
	if err != nil {
		return listing.WalkSummary{}, err
	}

	close(inventory.held)
	<-ctx.Done()
	return listing.WalkSummary{}, ctx.Err()
}

func TestFilesystemSummaryUsesFolderRelativeScope(t *testing.T) {
	record := openV1Record(t)
	root := t.TempDir()
	folder := filepath.Join(root, "lab")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "a"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	disk := record.addFilesystem(t, root)
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: folder, Output: dataset, Metadata: filesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"lab/a", "lab-old"} {
		if _, err := record.register(t.Context(), disk.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
	imported, err := record.importInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("import folder for summary = (%+v, %v), want in use", imported, err)
	}

	inside, err := record.path(t.Context(), disk.ID, "lab/a")
	if err != nil || inside.Observation == nil || inside.Observation.InventoryID == nil || *inside.Observation.InventoryID != imported.Inventory.ID {
		t.Fatalf("inside observation = (%+v, %v), want imported inventory", inside.Observation, err)
	}
	for _, path := range []string{"", "lab-old"} {
		outside, err := record.path(t.Context(), disk.ID, path)
		if err != nil || outside.Observation != nil {
			t.Fatalf("outside observation of %q = (%+v, %v), want none", path, outside.Observation, err)
		}
	}

	t.Run("folder", func(t *testing.T) {
		report, err := record.client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{Path: new("lab")})
		if err != nil {
			t.Fatal(err)
		}
		if report.JSON200 == nil || report.JSON200.Subtree.FileCount == nil || *report.JSON200.Subtree.FileCount != 1 {
			t.Fatalf("summary of lab = %s, want one file", report.Body)
		}
	})
	t.Run("above", func(t *testing.T) {
		_, err := record.client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.HTTPStatus() != 409 || refusal.Details()["reason"] != "outside_prefix" {
			t.Fatalf("summary of root = %v, want outside_prefix", err)
		}
	})
}
