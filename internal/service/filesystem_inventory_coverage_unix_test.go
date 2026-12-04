// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

// requestInventory requests an inventory of the Filesystem work of
// record through the production backend, waits for it to settle, and
// returns it as read then: completed and in use.
func requestInventory(t *testing.T, record *listerRecord) map[string]any {
	t.Helper()
	settled := listOnce(t, record)
	if settled["in_use"] != true {
		t.Fatalf("settled inventory = %v, want it in use", settled)
	}
	return settled
}

// settledCoverage is the coverage of a settled inventory's result.
func settledCoverage(settled map[string]any) any {
	return settled["result"].(map[string]any)["coverage"]
}

// keptFromInventory refreshes path from the inventory in use through
// refreshPath of the production backend, and returns the reason it kept
// what it had, or "" when it did not keep it.
func keptFromInventory(t *testing.T, ctx context.Context, harness refreshHarness, path string) string {
	t.Helper()
	status, body := harness.refresh(t, ctx, harness.id.String(), path, `{"source": "inventory"}`)
	if status != http.StatusOK {
		t.Fatalf("refresh of %q from the inventory = %d %v", path, status, body)
	}
	unchanged, _ := at(body, "unchanged").([]any)
	if at(body, "updated_count") != 0.0 || len(unchanged) != 1 {
		t.Fatalf("refresh of %q from the inventory = %v, want it kept", path, body)
	}
	reason, _ := at(unchanged[0], "reason").(string)
	return reason
}

// wiredHarness is a refreshHarness of the Filesystem id at root, over the
// production backend of the record at home.
func wiredHarness(t *testing.T, home Home, id extid.StorageID, root string) refreshHarness {
	t.Helper()
	v1 := openWired(t, func() (server.Backend, func() error, error) {
		return OpenBackend(t.Context(), home, "test")
	})
	return refreshHarness{v1: v1, id: id, root: root, home: home}
}

// TestRequestedFilesystemInventoryOnOneDeviceLeftNothingOut requests an
// inventory of a tree on one device that the listing reads whole: it is
// kept to its root's filesystem, met no top of another mount and could
// read everything, so it is full, and a path registered after it began,
// at which it found nothing, keeps what it had because it was registered
// later.
func TestRequestedFilesystemInventoryOnOneDeviceLeftNothingOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	home := Home(filepath.Join(t.TempDir(), "home"))
	root := t.TempDir()
	record := openListerRecord(t, home, root)
	harness := wiredHarness(t, home, workID(t, record), root)
	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dir", "b.txt"), []byte("bbb"), 0o600); err != nil {
		t.Fatal(err)
	}

	settled := requestInventory(t, record)
	if coverage := settledCoverage(settled); coverage != "full" {
		t.Fatalf("coverage = %v, want full for a listing kept to one filesystem that met no other", coverage)
	}

	harness.register(t, "later")
	if reason := keptFromInventory(t, ctx, harness, "later"); reason != "registered_later" {
		t.Fatalf("later kept for %q, want registered_later", reason)
	}
}

// TestFilesystemInventoryRefreshKeepsPathsHiddenByABoundary settles a
// hidden descendant and a missing sibling together in the real record.
func TestFilesystemInventoryRefreshKeepsPathsHiddenByABoundary(t *testing.T) {
	ctx := t.Context()
	home := Home(filepath.Join(t.TempDir(), "home"))
	root := t.TempDir()
	record := openListerRecord(t, home, root)
	id := workID(t, record)
	harness := wiredHarness(t, home, id, root)
	harness.register(t, "data", "data/mount", "data/mount/kept", "data/missing")
	kept := filepath.Join(root, "data", "mount", "kept")
	if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if status, body := harness.refresh(t, ctx, id.String(), "data/mount/kept", `{"source":"live"}`); status != http.StatusOK {
		t.Fatalf("initial live observation = %d %v", status, body)
	}

	started := time.Now().UTC().Add(time.Second)
	finished := started.Add(time.Second)
	inventoryID := extid.Payload{2}
	digest := strings.Repeat("a", 64)
	handle := storage.InventoryHandleRecord{InventoryID: &inventoryID, Location: t.TempDir(), AttachedAt: finished, PublishedAt: finished, ManifestSHA256: digest}
	inUse := storage.InventoryInUse{ID: inventoryID, Completed: true, ListingStartedAt: &started, ListingFinishedAt: &finished}
	_, _, err := record.backend.Store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID: inventoryID, StorageID: id, Location: handle.Location, ImportedAt: started,
		Result: storage.InventoryResult{
			Coverage: storage.InventoryCoverageFull, ListingStartedAt: &started,
			ListingFinishedAt: finished, ManifestSHA256: digest,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := record.backend.Store.AttachInventoryHandle(ctx, id, handle, nil); err != nil {
		t.Fatal(err)
	}

	resolver := boundaryInventoryResolver{inventory: localfs.Inventory{Lister: inventoryRowsWithBoundary(), ListedAt: finished}}
	refresher := storage.NewRefresher(record.backend.Store, resolver, record.backend.Service, nil)
	read, err := refresher.ReadInventory(ctx, id, "data", inUse, handle)
	if err != nil {
		t.Fatal(err)
	}
	settled, err := record.backend.Store.PublishPathRefresh(ctx, id, read)
	if err != nil {
		t.Fatal(err)
	}
	if kind := at(harness.path(t, "data/missing"), "observation.kind"); kind != "absent" {
		t.Fatalf("missing sibling kind = %v, want absent", kind)
	}
	unchanged := settled.Unchanged
	if len(unchanged) != 1 || unchanged[0].Path != "data/mount/kept" || unchanged[0].Reason != storage.UnchangedNotReached {
		t.Fatalf("hidden descendant must stay not_reached: %+v", settled)
	}
	if kind := at(harness.path(t, "data/mount/kept"), "observation.kind"); kind != "file" {
		t.Fatalf("hidden descendant's prior kind = %v, want file", kind)
	}
	boundary := at(harness.path(t, "data/mount"), "observation")
	if at(boundary, "kind") != "directory" || at(boundary, "coverage") != "full" ||
		at(boundary, "subtree.allocated_bytes") != 0.0 || at(boundary, "exclusions.nested_mount") != 1.0 {
		t.Fatalf("boundary observation = %v, want full directory with zero blocks and one nested_mount", boundary)
	}
}

// boundaryInventoryResolver binds an in-memory listing to the refresher.
type boundaryInventoryResolver struct {
	*refreshObserverResolver
	inventory localfs.Inventory
}

func (resolver boundaryInventoryResolver) ResolveInventory(context.Context, extid.StorageID, storage.RefreshBinding, storage.InventoryHandleRecord) (observation.MultiSource, error) {
	return resolver, nil
}

func (resolver boundaryInventoryResolver) ObserveMany(ctx context.Context, target observation.Target, paths []string, _ observation.Limits) ([]observation.TargetResult, error) {
	return localfs.ObserveInventory(ctx, resolver.inventory, target, paths, "test")
}

// otherDevices reports whether two paths are on different devices.
func otherDevices(t *testing.T, one, two string) bool {
	t.Helper()
	first, err := os.Stat(one)
	if err != nil {
		return false
	}
	second, err := os.Stat(two)
	if err != nil {
		return false
	}
	a, ok := first.Sys().(*syscall.Stat_t)
	b, okToo := second.Sys().(*syscall.Stat_t)
	return ok && okToo && a.Dev != b.Dev
}
