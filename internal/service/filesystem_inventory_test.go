// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// localExpectation is a local fixture's DuckDB-derived content: every entry,
// with keys and link targets base64.
type localExpectation struct {
	Entries []struct {
		Key          []byte  `json:"key"`
		Kind         string  `json:"kind"`
		Size         *int64  `json:"size"`
		LastModified *string `json:"last_modified"`
		LinkTarget   []byte  `json:"link_target"`
	} `json:"entries"`
}

func loadLocalExpectation(t *testing.T, name string) localExpectation {
	t.Helper()
	data, err := os.ReadFile(swathtest.Dataset(t, name) + ".expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var expected localExpectation
	if err := json.Unmarshal(data, &expected); err != nil {
		t.Fatal(err)
	}
	return expected
}

// directorySubtree is a directory's expected totals, computed from the
// expectation's rows: the files beneath it, their bytes, nil when one has no
// size, and their newest time, nil when one has none or none is counted; nil
// for an entry that is not a directory.
func (expected localExpectation) directorySubtree(key string, kind explore.EntryKind) *explore.EntrySubtree {
	if kind != explore.EntryKindDirectory {
		return nil
	}
	subtree := &explore.EntrySubtree{}
	var bytes int64
	var newest time.Time
	sized, timed := true, true
	for _, entry := range expected.Entries {
		if entry.Kind != "file" || !strings.HasPrefix(string(entry.Key), key) {
			continue
		}
		subtree.Files++
		if entry.LastModified == nil {
			timed = false
		} else if modified := fixtureTime(*entry.LastModified); modified.After(newest) {
			newest = modified
		}
		if entry.Size == nil {
			sized = false
			continue
		}
		bytes += *entry.Size
	}
	if sized {
		subtree.AllocatedBytes = &bytes
	}
	if timed && subtree.Files > 0 {
		subtree.ModifiedAt = &newest
	}
	return subtree
}

// fixtureTime parses a time as the expectation files write it.
func fixtureTime(value string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07", "2006-01-02 15:04:05.999999999"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed
		}
	}
	panic("fixture time " + value)
}

// sameSubtree compares the files, bytes (subtreeBytes) and newest time of
// two subtrees.
func sameSubtree(got, want *explore.EntrySubtree) bool {
	if got == nil || want == nil {
		return got == want
	}
	gotBytes, wantBytes := subtreeBytes(got), subtreeBytes(want)
	if got.Files != want.Files || (gotBytes == nil) != (wantBytes == nil) || (got.ModifiedAt == nil) != (want.ModifiedAt == nil) {
		return false
	}
	if got.ModifiedAt != nil && !got.ModifiedAt.Equal(*want.ModifiedAt) {
		return false
	}
	return gotBytes == nil || *gotBytes == *wantBytes
}

// subtreeBytes is the one byte figure the fixtures' expectations give: the
// space on disk when the listing recorded it, else the length.
func subtreeBytes(subtree *explore.EntrySubtree) *int64 {
	if subtree.AllocatedBytes != nil {
		return subtree.AllocatedBytes
	}
	return subtree.SizeBytes
}

// children returns the expected immediate entries of the directory key
// scope ("" for the root), in key order.
func (expected localExpectation) children(scope string) []string {
	var keys []string
	for _, entry := range expected.Entries {
		key := string(entry.Key)
		rest, ok := strings.CutPrefix(key, scope)
		if !ok || rest == "" || strings.Contains(strings.TrimSuffix(rest, "/"), "/") {
			continue
		}
		keys = append(keys, key)
	}
	return keys
}

// TestFilesystemInventoryContents browses a Filesystem from its inventory,
// with and without sizes, in pages of 1, 2 and 100:
// every entry of every kind with the fields a live listing uses, symlinks not
// followed, empty directories listed, and a name that is not UTF-8 shown
// inert with its key bytes. The tree is never read.
func TestFilesystemInventoryContents(t *testing.T) {
	for _, fixture := range []string{swathtest.LocalEntries, swathtest.LocalNames} {
		t.Run(fixture, func(t *testing.T) {
			ctx := context.Background()
			selected := openV1Record(t)
			id, root := selected.InventoryFilesystemID(t)
			seedGroupInventory(t, selected.backend, id, swathtest.LocalAt(t, fixture, root))
			expected := loadLocalExpectation(t, fixture)

			for _, scope := range []string{"", "dir/", "dir/nested/", "empty/"} {
				for _, limit := range []int{1, 2, 100} {
					listed := listFilesystemInventory(t, selected, id, strings.TrimSuffix(scope, "/"), limit)
					var keys []string
					for _, entry := range listed {
						keys = append(keys, entryKey(entry))
						checkFilesystemEntry(t, expected, entry)
					}
					if want := expected.children(scope); strings.Join(keys, "|") != strings.Join(want, "|") {
						t.Fatalf("children of %q in pages of %d = %q, want %q", scope, limit, keys, want)
					}
				}
			}

			for _, path := range []string{"a.txt", "link", "missing"} {
				_, err := selected.backend.Explore.ListEntries(ctx, id, path, explore.EntriesRequest{Limit: 100})
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath {
					t.Errorf("entries of %q = %v, want INVALID_PATH", path, err)
					continue
				}
				want := map[string]any{"path": path}
				switch path {
				case "a.txt":
					want["reason"] = "not_a_folder"
				case "missing":
					want["reason"] = "not_in_inventory"
				}
				if !maps.Equal(failure.Details(), want) {
					t.Errorf("entries of %q: details = %v, want %v", path, failure.Details(), want)
				}
			}
		})
	}
}

// entryKey is a listed entry's key as the listing records it, a
// directory's ending in "/".
func entryKey(entry explore.Entry) string {
	if entry.Kind == explore.EntryKindDirectory {
		return string(entry.Key) + "/"
	}
	return string(entry.Key)
}

// listFilesystemInventory reads every entry of one level of a Filesystem
// from its inventory, in pages of limit.
func listFilesystemInventory(t *testing.T, selected *v1Record, id extid.StorageID, path string, limit int) []explore.Entry {
	t.Helper()
	var items []explore.Entry
	var cursor *string
	for {
		page, err := selected.backend.Explore.ListEntries(context.Background(), id, path, explore.EntriesRequest{Limit: limit, Cursor: cursor})
		if err != nil {
			t.Fatalf("entries of %q (limit %d): %v", path, limit, err)
		}
		if page.Source != storage.EntrySourceInventory || len(page.Items) > limit {
			t.Fatalf("page of %q = %+v", path, page)
		}
		items = append(items, page.Items...)
		if page.NextCursor == nil {
			if cursor == nil && (page.Total == nil || *page.Total != int64(len(page.Items))) {
				t.Fatalf("single page of %q total = %v", path, page.Total)
			}
			return items
		}
		cursor = page.NextCursor
	}
}

// entryKinds maps swath's local entry kinds to the kinds a Filesystem
// listing reports.
var entryKinds = map[string]explore.EntryKind{"file": explore.EntryKindFile, "dir": explore.EntryKindDirectory, "symlink": explore.EntryKindSymlink}

func checkFilesystemEntry(t *testing.T, expected localExpectation, entry explore.Entry) {
	t.Helper()
	key := entryKey(entry)
	for _, want := range expected.Entries {
		if string(want.Key) != key {
			continue
		}
		wantKind, ok := entryKinds[want.Kind]
		if !ok {
			wantKind = explore.EntryKindOther
		}
		if entry.Kind != wantKind {
			t.Fatalf("%q kind = %v, want %s", key, entry.Kind, wantKind)
		}
		if wantSubtree := expected.directorySubtree(key, wantKind); !sameSubtree(entry.Subtree, wantSubtree) {
			t.Fatalf("%q subtree = %+v, want %+v", key, entry.Subtree, wantSubtree)
		}
		switch {
		case wantKind == explore.EntryKindFile && want.Size != nil:
			if entry.Exact == nil || entry.Exact.AllocatedBytes == nil || *entry.Exact.AllocatedBytes != *want.Size || !equalTimeText(entry.Exact.ModifiedAt, want.LastModified) {
				t.Fatalf("%q exact = %+v, want %d bytes at %v", key, entry.Exact, *want.Size, want.LastModified)
			}
		case wantKind == explore.EntryKindFile:
			if entry.Exact != nil && entry.Exact.AllocatedBytes != nil {
				t.Fatalf("%q exact = %+v, want no length", key, entry.Exact)
			}
		case entry.Exact != nil:
			t.Fatalf("%q exact = %+v, want none", key, entry.Exact)
		}
		if (entry.LinkTarget == nil) != (want.LinkTarget == nil) || !bytes.Equal(entry.LinkTarget, want.LinkTarget) {
			t.Fatalf("%q link target = %q, want %q", key, entry.LinkTarget, want.LinkTarget)
		}
		text := strings.TrimSuffix(key, "/")
		if utf8.ValidString(text) {
			if entry.Path == nil || *entry.Path != text {
				t.Fatalf("%q path = %v", key, entry.Path)
			}
		} else if entry.Path != nil || entry.Registration != nil {
			t.Fatalf("%q inert entry = (path %v, registration %+v)", key, entry.Path, entry.Registration)
		}
		return
	}
	t.Fatalf("unexpected entry %q", key)
}

// equalTimeText compares a time to DuckDB's microsecond UTC text.
func equalTimeText(got *time.Time, want *string) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return got.UTC().Format("2006-01-02T15:04:05.000000Z") == *want
}

// TestFilesystemInventoryCursorsAndFailures refuses a page token in another
// directory or once the inventory it was issued for is replaced, and
// fails, never falling back to the tree, when the inventory in use cannot
// be read.
func TestFilesystemInventoryCursorsAndFailures(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)
	first := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	seedGroupInventory(t, selected.backend, id, first)
	page, err := selected.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 1})
	if err != nil || page.NextCursor == nil {
		t.Fatalf("first page = (%+v, %v)", page, err)
	}
	if _, err := selected.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 1, Cursor: page.NextCursor}); err != nil {
		t.Fatalf("second page: %v", err)
	}
	if _, err := selected.backend.Explore.ListEntries(ctx, id, "dir", explore.EntriesRequest{Limit: 1, Cursor: page.NextCursor}); !swathtest.HasCode(err, apierr.CodeInvalidCursor) {
		t.Fatalf("cursor in another directory = %v", err)
	}
	seedGroupInventory(t, selected.backend, id, swathtest.LocalAt(t, swathtest.LocalNames, root))
	if _, err := selected.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 1, Cursor: page.NextCursor}); !swathtest.HasCode(err, apierr.CodeInvalidCursor) {
		t.Fatalf("stale cursor = %v", err)
	}

	unreadable := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	seedGroupInventory(t, selected.backend, id, unreadable)
	if err := os.RemoveAll(filepath.Join(unreadable, "data")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "only-in-the-tree"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	listed, err := selected.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100})
	if err == nil {
		t.Fatalf("unreadable inventory listed %+v", listed.Items)
	}
}

// TestOtherMachineFilesystemBrowsesItsInventory browses an inventory of a Filesystem recorded on another machine, whose tree this
// machine cannot read, and still refuses a live refresh of it.
func TestOtherMachineFilesystemBrowsesItsInventory(t *testing.T) {
	ctx := context.Background()
	home := Home(t.TempDir())
	database := home.DatabasePath()
	selected := openV1RecordAt(t, home)
	id, root := selected.InventoryFilesystemID(t)
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	moveToMachine(t, db, id.Payload, "laptop")

	seedGroupInventory(t, selected.backend, id, swathtest.LocalAt(t, swathtest.LocalEntries, root))
	page, err := selected.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, entry := range page.Items {
		keys = append(keys, entryKey(entry))
	}
	if want := loadLocalExpectation(t, swathtest.LocalEntries).children(""); strings.Join(keys, "|") != strings.Join(want, "|") {
		t.Fatalf("root contents = %q, want %q", keys, want)
	}
}

// TestFilesystemInventoryStoppedAtMounts browses a listing that stopped at
// mount points (one_filesystem): an empty directory on the root's device,
// which a sibling with entries shows, is no mount point it stopped at and
// lists in full, as do a directory with entries and an empty one in an
// unfiltered listing. One on another device is TestExcludedMountComparesDevices.
func TestFilesystemInventoryStoppedAtMounts(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	browse := func(location, path string) explore.EntryPage {
		t.Helper()
		id, root := selected.InventoryFilesystemID(t)
		dataset := swathtest.LocalAt(t, swathtest.LocalEntries, root)
		if location == "one_filesystem" {
			swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
				swathtest.Extension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
			})
		}
		seedGroupInventory(t, selected.backend, id, dataset)
		page, err := selected.backend.Explore.ListEntries(ctx, id, path, explore.EntriesRequest{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return page
	}

	if page := browse("one_filesystem", "empty"); len(page.Items) != 0 || page.Total == nil || *page.Total != 0 || page.Truncated || page.Source != storage.EntrySourceInventory || page.InventoryID == nil {
		t.Fatalf("empty directory on the root's device = %+v, want the inventory's empty full page", page)
	}
	if page := browse("one_filesystem", "dir"); len(page.Items) == 0 || page.Truncated {
		t.Fatalf("directory with entries = %+v, want it in full", page)
	}
	if page := browse("unfiltered", "empty"); len(page.Items) != 0 || page.Total == nil || *page.Total != 0 || page.Truncated {
		t.Fatalf("empty directory of an unfiltered listing = %+v, want an empty full page", page)
	}
}

// TestFilesystemInventoryExcludedEntryTruncatesItsAncestors browses a
// listing that left a folder out by design, as varve's listings leave out
// their own inventory folder: every level at or above it keeps its rows and
// is not complete, since a row's subtree figures miss the folder, and a
// disjoint sibling level is complete.
func TestFilesystemInventoryExcludedEntryTruncatesItsAncestors(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)
	dataset := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["exclusions"] = []any{"dir/nested/inventories/"}
	})
	seedGroupInventory(t, selected.backend, id, dataset)

	for _, path := range []string{"", "dir", "dir/nested"} {
		page, err := selected.backend.Explore.ListEntries(ctx, id, path, explore.EntriesRequest{Limit: 100})
		if err != nil || len(page.Items) == 0 || page.Total == nil || page.Truncated || page.UnreadEntries != 0 || !page.ExcludedBelow {
			t.Fatalf("level %q at or above the folder left out = (%+v, %v), want its rows with an excluded entry", path, page, err)
		}
	}
	page, err := selected.backend.Explore.ListEntries(ctx, id, "empty", explore.EntriesRequest{Limit: 100})
	if err != nil || page.Total == nil || page.ExcludedBelow {
		t.Fatalf("disjoint sibling level = (%+v, %v), want no excluded entry", page, err)
	}
}

// TestFilesystemInventoryDirectoryTotals gives each listed directory its
// files beneath it, as a Filesystem refresh counts them: files only, their
// bytes, unknown bytes when the listing has no sizes, and in a
// one_filesystem listing the same totals for an empty directory on the
// root's device, which is no mount point it stopped at.
func TestFilesystemInventoryDirectoryTotals(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	listing := func(fixture string, filters []any) map[string]*explore.EntrySubtree {
		t.Helper()
		id, root := selected.InventoryFilesystemID(t)
		dataset := swathtest.LocalAt(t, fixture, root)
		if filters != nil {
			swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
				swathtest.Extension(manifest)["coverage"].(map[string]any)["filters"] = filters
			})
		}
		seedGroupInventory(t, selected.backend, id, dataset)
		page, err := selected.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		subtrees := map[string]*explore.EntrySubtree{}
		for _, item := range page.Items {
			subtrees[string(item.Key)] = item.Subtree
		}
		return subtrees
	}

	full := listing(swathtest.LocalEntries, nil)
	for path, want := range map[string]struct{ files, bytes int64 }{
		"dir":   {2, 8192},
		"empty": {0, 0},
	} {
		if got := full[path]; got == nil || got.Files != want.files || got.AllocatedBytes == nil || *got.AllocatedBytes != want.bytes {
			t.Fatalf("%s totals = %+v, want %d files of %d bytes", path, got, want.files, want.bytes)
		}
	}
	if full["a.txt"] != nil || full["link"] != nil {
		t.Fatalf("a file or symlink has totals: %+v, %+v", full["a.txt"], full["link"])
	}

	if names := listing(swathtest.LocalNames, nil)["dir"]; names == nil || names.Files != 2 || names.AllocatedBytes != nil {
		t.Fatalf("names-only dir totals = %+v, want 2 files of unknown bytes", names)
	}
	mounts := listing(swathtest.LocalEntries, []any{map[string]any{"filter": "one_file_system", "value": nil}})
	if empty := mounts["empty"]; empty == nil || empty.Files != 0 || empty.AllocatedBytes == nil || *empty.AllocatedBytes != 0 || mounts["dir"] == nil {
		t.Fatalf("one_filesystem totals: empty %+v, dir %+v, want 0 files of 0 bytes for the empty directory on the root's device", empty, mounts["dir"])
	}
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
	disk := record.AddFilesystem(t, root)
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: folder, Output: dataset, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"lab/a", "lab-old"} {
		if _, err := record.Register(t.Context(), disk.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
	imported, err := record.ImportListing(t.Context(), disk.ID, swathtest.Import{Location: dataset})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("import folder for summary = (%+v, %v), want in use", imported, err)
	}

	inside, err := record.Path(t.Context(), disk.ID, "lab/a")
	if err != nil || inside.Observation == nil || inside.Observation.InventoryID == nil || *inside.Observation.InventoryID != imported.Inventory.ID {
		t.Fatalf("inside observation = (%+v, %v), want imported inventory", inside.Observation, err)
	}
	for _, path := range []string{"", "lab-old"} {
		outside, err := record.Path(t.Context(), disk.ID, path)
		if err != nil || outside.Observation != nil {
			t.Fatalf("outside observation of %q = (%+v, %v), want none", path, outside.Observation, err)
		}
	}

	t.Run("folder", func(t *testing.T) {
		report, err := record.Client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{Path: new("lab")})
		if err != nil {
			t.Fatal(err)
		}
		if report.JSON200 == nil || report.JSON200.Subtree.FileCount == nil || *report.JSON200.Subtree.FileCount != 1 {
			t.Fatalf("summary of lab = %s, want one file", report.Body)
		}
	})
	t.Run("above", func(t *testing.T) {
		_, err := record.Client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.HTTPStatus() != 409 || refusal.Details()["reason"] != "outside_prefix" {
			t.Fatalf("summary of root = %v, want outside_prefix", err)
		}
	})
}
