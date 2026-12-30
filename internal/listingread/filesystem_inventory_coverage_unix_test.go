// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingread_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// wiredHarness is a RefreshHarness of the Filesystem id at root, over the
// production backend of the record at home.
func wiredHarness(t *testing.T, home Home, id extid.StorageID, root string) swathtest.RefreshHarness {
	t.Helper()
	return swathtest.WiredRefreshHarness(t, string(home), id, root, func() (server.Backend, func() error, error) {
		return openBackend(t.Context(), home, "test")
	})
}

// TestFilesystemInventoryRefreshKeepsPathsHiddenByABoundary settles a
// hidden descendant and a missing sibling together in the real record.
func TestFilesystemInventoryRefreshKeepsPathsHiddenByABoundary(t *testing.T) {
	ctx := t.Context()
	home := Home(filepath.Join(t.TempDir(), "home"))
	root := t.TempDir()
	record := openListerRecord(t, home, root)
	id := record.WorkID(t)
	harness := wiredHarness(t, home, id, root)
	harness.Register(t, "data", "data/mount", "data/mount/kept", "data/missing")
	kept := filepath.Join(root, "data", "mount", "kept")
	if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if status, body := harness.Refresh(t, ctx, id.String(), "data/mount/kept", `{"source":"live"}`); status != http.StatusOK {
		t.Fatalf("initial live observation = %d %v", status, body)
	}

	started := time.Now().UTC().Add(time.Second)
	finished := started.Add(time.Second)
	inventoryID := extid.Payload{2}
	digest := strings.Repeat("a", 64)
	handle := storage.InventoryHandleRecord{InventoryID: &inventoryID, Location: t.TempDir(), AttachedAt: finished, PublishedAt: finished, ManifestSHA256: digest}
	inUse := storage.InventoryInUse{ID: inventoryID, Completed: true, ListingStartedAt: &started, ListingFinishedAt: &finished}
	_, _, err := record.Store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID: inventoryID, StorageID: id, Location: handle.Location, ImportedAt: started,
		Result: storage.InventoryResult{
			Coverage: storage.InventoryCoverageFull, ListingStartedAt: &started,
			FileCount:         new(int64(0)),
			ListingFinishedAt: finished, ManifestSHA256: digest,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := swathtest.PutInventoryInUse(ctx, record.Store, id, inventoryID, handle, finished); err != nil {
		t.Fatal(err)
	}

	resolver := boundaryInventoryResolver{inventory: localfs.Inventory{Lister: listingread.InventoryRowsWithBoundaryForTest(), ListedAt: finished}}
	refresher := storage.NewRefresher(record.Store, resolver, record.Backend.Service, nil)
	read, err := refresher.ReadInventory(ctx, id, "data", inUse, handle)
	if err != nil {
		t.Fatal(err)
	}
	settled, err := record.Store.PublishPathRefresh(ctx, id, read)
	if err != nil {
		t.Fatal(err)
	}
	if kind := swathtest.At(harness.Path(t, "data/missing"), "observation.kind"); kind != "absent" {
		t.Fatalf("missing sibling kind = %v, want absent", kind)
	}
	unchanged := settled.Unchanged
	if len(unchanged) != 1 || unchanged[0].Path != "data/mount/kept" || unchanged[0].Reason != storage.UnchangedNotReached {
		t.Fatalf("hidden descendant must stay not_reached: %+v", settled)
	}
	if kind := swathtest.At(harness.Path(t, "data/mount/kept"), "observation.kind"); kind != "file" {
		t.Fatalf("hidden descendant's prior kind = %v, want file", kind)
	}
	boundary := swathtest.At(harness.Path(t, "data/mount"), "observation")
	if swathtest.At(boundary, "kind") != "directory" || swathtest.At(boundary, "coverage") != "full" ||
		swathtest.At(boundary, "subtree.allocated_bytes") != 0.0 || swathtest.At(boundary, "exclusions.nested_mount") != 1.0 {
		t.Fatalf("boundary observation = %v, want full directory with zero blocks and one nested_mount", boundary)
	}
}

// boundaryInventoryResolver binds an in-memory listing to the refresher.
type boundaryInventoryResolver struct {
	storage.RefreshResolver
	inventory localfs.Inventory
}

func (resolver boundaryInventoryResolver) ResolveInventory(context.Context, extid.StorageID, storage.RefreshBinding, storage.InventoryHandleRecord) (observation.MultiSource, error) {
	return resolver, nil
}

func (resolver boundaryInventoryResolver) ObserveMany(ctx context.Context, target observation.Target, paths []string, _ observation.Limits) ([]observation.TargetResult, error) {
	return localfs.ObserveInventory(ctx, resolver.inventory, target, paths, "test")
}
