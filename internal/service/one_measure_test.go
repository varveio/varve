// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// measure is a directory's files, bytes and newest time as one figure, so
// that the refresh, the usage report and Browse compare whole.
type measure struct {
	count    int64
	bytes    int64
	newest   time.Time
	undated  bool
	reported bool
}

func refreshMeasure(t *testing.T, selected *v1Record, id extid.StorageID, path string) measure {
	t.Helper()

	observation := observationOf(t, selected, id, path)
	if observation == nil || observation.Stats == nil {
		t.Fatalf("%q refresh = %+v, want stats", path, observation)
	}
	stats := observation.Stats
	return newMeasure(stats.Count, stats.AllocatedBytes, stats.ModifiedAt)
}

func newMeasure(count int64, bytes *int64, newest *time.Time) measure {
	figure := measure{count: count, reported: bytes != nil, undated: newest == nil}
	if bytes != nil {
		figure.bytes = *bytes
	}
	if newest != nil {
		figure.newest = newest.UTC()
	}
	return figure
}

// browseMeasures are the directory rows of one Browse page from the
// inventory, by path.
func browseMeasures(t *testing.T, selected *v1Record, id extid.StorageID, path string) map[string]measure {
	t.Helper()

	page, err := selected.backend.Explore.ListEntries(context.Background(), id, path, explore.EntriesRequest{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]measure{}
	for _, item := range page.Items {
		if item.Subtree != nil {
			subtree := item.Subtree
			rows[string(item.Key)] = newMeasure(subtree.Files, subtree.AllocatedBytes, subtree.ModifiedAt)
		}
	}
	return rows
}

// usageMeasures are a usage report's path and its children, by path. A
// usage report has no newest time, which is left out of their comparison.
func usageMeasures(t *testing.T, selected *v1Record, id extid.StorageID, path string) (measure, map[string]measure) {
	t.Helper()

	summary, err := selected.backend.Explore.Summarize(context.Background(), id, path, explore.UsageQuery{Depth: 1})
	if err != nil || summary.Path != path {
		t.Fatalf("%q usage report = (path %q, %v)", path, summary.Path, err)
	}
	children := map[string]measure{}
	for _, child := range summary.Children {
		children[child.Path] = newMeasure(child.Subtree.Files, child.Subtree.AllocatedBytes, nil)
	}
	return newMeasure(summary.Subtree.Files, summary.Subtree.AllocatedBytes, nil), children
}

// TestFilesystemFiguresAreOneMeasure lists, with the built-in swath, a tree
// with hard links inside one folder and across two sibling folders, a
// symlink, an empty folder and nested folders, and refreshes each folder
// in the root from that listing; the empty folder in the root is counted,
// since a folder beside it shows the root's device. For each folder, the refresh's stats, the usage report's figures and
// Browse's row totals are one number: files with a hard-linked file once,
// space on disk with every directory's own blocks, and, where Browse and
// the refresh both carry it, the newest time, at
// the root and one and two folders down.
func TestFilesystemFiguresAreOneMeasure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)

	for _, directory := range []string{"empty", "one/deep/deeper", "two/left", "two/right"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for file, size := range map[string]int{"a.txt": 2, "one/x": 5_000, "one/hard": 9_000, "one/deep/y": 1, "one/deep/deeper/z": 20_000, "two/left/shared": 12_000} {
		if err := os.WriteFile(filepath.Join(root, file), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"one/deep/hard-again": "one/hard", "two/right/shared-too": "two/left/shared"} {
		if err := os.Link(filepath.Join(root, target), filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	testtemp.Symlink(t, "a.txt", filepath.Join(root, "link"))
	folders := []string{"", "empty", "one", "one/deep", "two", "two/left", "two/right"}
	for _, path := range folders[1:] {
		if _, err := selected.Register(ctx, id.String(), apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}

	if listed := selected.ListInventory(t, id.String()); listed.Status != apiv1.InventoryStatusCompleted || !listed.InUse {
		t.Fatalf("inventory = %+v, want it completed and in use", listed)
	}
	refreshPaths(ctx, t, selected, id, swathtest.From(storage.EntrySourceInventory), "empty", "one", "two")

	refreshed := map[string]measure{}
	for _, path := range folders {
		refreshed[path] = refreshMeasure(t, selected, id, path)
	}
	if two := refreshed["two"]; two.count != 1 {
		t.Fatalf("two = %+v, want the file linked into both its folders once", two)
	}
	// The listing records the root folder, so the root's space on disk is
	// its own blocks and those of every row Browse lists in it; the link
	// carries none.
	rootOwn := spaceOnDisk(t, root)
	rootPage, err := selected.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	wantRoot := rootOwn
	for _, item := range rootPage.Items {
		switch {
		case item.Subtree != nil && item.Subtree.AllocatedBytes != nil:
			wantRoot += *item.Subtree.AllocatedBytes
		case item.Exact != nil && item.Exact.AllocatedBytes != nil:
			wantRoot += *item.Exact.AllocatedBytes
		case item.Kind == explore.EntryKindSymlink && item.Exact == nil:
		default:
			t.Fatalf("root Browse row %q = %+v, want space on disk", item.Key, item)
		}
	}
	if root := refreshed[""]; !root.reported || root.bytes != wantRoot {
		t.Fatalf("root = %+v, want %d bytes on disk", root, wantRoot)
	}

	for _, parent := range []string{"", "one", "two"} {
		scope, children := usageMeasures(t, selected, id, parent)
		want := refreshed[parent]
		if scope.count != want.count || scope.reported != want.reported || scope.bytes != want.bytes {
			t.Errorf("%q usage report scoped = %+v, refresh = %+v", parent, scope, want)
		}

		rows := browseMeasures(t, selected, id, parent)
		for _, path := range folders {
			if path == "" || path == parent || !strings.HasPrefix(path, parent) || strings.Contains(strings.TrimPrefix(strings.TrimPrefix(path, parent), "/"), "/") {
				continue
			}
			if rows[path] != refreshed[path] {
				t.Errorf("%q Browse row = %+v, refresh = %+v", path, rows[path], refreshed[path])
			}
			if child, listed := children[path]; listed && (child.count != refreshed[path].count || child.bytes != refreshed[path].bytes) {
				t.Errorf("%q usage report child = %+v, refresh = %+v", path, child, refreshed[path])
			} else if !listed && refreshed[path].count > 0 {
				t.Errorf("%q is not a usage report child of %q: %+v", path, parent, children)
			}
		}
	}

	// The empty folder in the root is on the root's device, which one shows,
	// so it is no mount point the listing stopped at, and its page is whole.
	page, err := selected.backend.Explore.ListEntries(ctx, id, "empty", explore.EntriesRequest{Limit: 100})
	if err != nil || page.Truncated || page.Total == nil || *page.Total != 0 {
		t.Fatalf("Browse of the empty folder = (%+v, %v), want a whole page of nothing", page, err)
	}

	t.Run("saved root allocation", func(t *testing.T) {
		// The saved figure replaces the root's own blocks; it differs from
		// any a test host gives a small folder.
		before, _ := usageMeasures(t, selected, id, "")
		const rootBytes = 1 << 20
		dataset := swathtest.ListingWithRootAllocation(t, root, new(int64(rootBytes)))
		imported, err := selected.ImportInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: dataset})
		if err != nil || !imported.Inventory.InUse {
			t.Fatalf("import with saved root allocation = %+v, %v", imported, err)
		}

		store := selected.store
		binding, err := store.InventoryListingBinding(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		handle, attached, err := store.GetInventoryHandle(ctx, id)
		if err != nil || !attached {
			t.Fatalf("inventory handle = %+v, attached %t, %v", handle, attached, err)
		}
		reads := listingread.New(store, listingread.Options{})
		t.Cleanup(func() { _ = reads.Close() })
		observer, err := reads.Resolver("test").(storage.InventoryRefreshObserverResolver).ResolveInventory(ctx, id, binding, handle)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = observer.(io.Closer).Close() })

		results, err := observer.ObserveMany(ctx, observation.Target{}, []string{""}, observation.Limits{})
		if err != nil || len(results) != 1 || !results[0].Meaningful {
			t.Fatalf("inventory root refresh = %+v, %v", results, err)
		}
		observation := storage.ObservationOf(results[0].Result)
		if observation.Stats == nil {
			t.Fatal("inventory root refresh did not return stats")
		}

		want := newMeasure(before.count, new(before.bytes-rootOwn+rootBytes), nil)
		usage, _ := usageMeasures(t, selected, id, "")
		if usage != want {
			t.Errorf("root usage report = %+v, want %+v", usage, want)
		}
		if refreshed := newMeasure(observation.Stats.Count, observation.Stats.AllocatedBytes, nil); refreshed != want {
			t.Errorf("inventory root refresh = %+v, want %+v", refreshed, want)
		}
		if published := imported.Inventory.Result; published == nil || published.AllocatedBytes == nil || *published.AllocatedBytes != want.bytes {
			t.Errorf("published inventory result = %s, want %d allocated bytes", swathtest.AsJSON(t, published), want.bytes)
		}
	})
}

// TestFilesystemUnreadCountIsTheRuns attaches a listing that could not read
// two entries and left a folder out by design, as varve's listings leave
// out their own inventory folder: a refresh's io_error on every directory,
// Browse's warning and the usage report's unread entries all count the run's
// two, and nothing counts the folder left out.
func TestFilesystemUnreadCountIsTheRuns(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)
	directories := []string{"", "dir", "dir/nested"}

	location := swathtest.RefreshableDatasetAt(t, swathtest.LocalEntries, root)
	swathtest.EditManifest(t, location, func(manifest map[string]any) {
		coverage := swathtest.Extension(manifest)["coverage"].(map[string]any)
		coverage["complete"], coverage["unreadable"] = false, 2
		coverage["exclusions"] = []any{"dir/inventories/"}
	})
	if err := selected.ImportInUse(ctx, id.String(), location); err != nil {
		t.Fatal(err)
	}
	// Registered after the import, so that their first figures come from
	// the listing, not a live read of the empty tree.
	for _, path := range directories[1:] {
		if _, err := selected.Register(ctx, id.String(), apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
	refreshPaths(ctx, t, selected, id, swathtest.From(storage.EntrySourceInventory), "dir")

	for _, path := range directories {
		observation := observationOf(t, selected, id, path)
		if observation == nil || observation.IOErrorCount != 2 || observation.NestedMountCount != 0 {
			t.Errorf("%q = %+v, want the run's 2 unread entries alone", path, observation)
		}
	}
	page, err := selected.backend.Explore.ListEntries(ctx, id, "dir", explore.EntriesRequest{Limit: 100})
	if err != nil || page.UnreadEntries != 2 {
		t.Fatalf("Browse unread entries = (%+v, %v), want the run's 2", page, err)
	}
	summary, err := selected.backend.Explore.Summarize(ctx, id, "", explore.UsageQuery{Depth: 1})
	if err != nil || summary.UnreadEntries != 2 {
		t.Fatalf("usage report unread = (%v, %v), want the run's 2", summary.UnreadEntries, err)
	}
}
