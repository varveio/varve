// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingread_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// ownFolder is a partialFolder whose Varve home is top/home, inside the
// listed tree, so that its listing leaves out its own output folder,
// whose path, which Varve registers, is ownOutput.
type ownFolder struct {
	partialFolder
	ownOutput string
}

// newOwnFolder lists the inventory with Varve's home at top/home and a
// file in top, with top/locked unreadable before the listing when locked.
func newOwnFolder(t *testing.T) ownFolder {
	t.Helper()
	folder := newPartialFolderHome(t, false, "top/home")
	return ownFolder{partialFolder: folder, ownOutput: folder.OwnOutput(t, folder.inventory)}
}

// TestPlainWalkAroundTheInventorysFolderReadsWhatIsGone: a refresh of a
// folder holding the inventory's own folder that swath declines before
// its walk, here for a base version the inventory does not hold, falls
// back to a plain walk, which reads that folder like any other: a
// registered folder removed from it is absent, not one the walk left out
// by design.
func TestPlainWalkAroundTheInventorysFolderReadsWhatIsGone(t *testing.T) {
	folder := newOwnFolder(t)
	gone := folder.ownOutput + "/gone"
	if err := os.Mkdir(filepath.Join(folder.work, filepath.FromSlash(gone)), 0o755); err != nil {
		t.Fatal(err)
	}
	if status, body := folder.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"`+gone+`","refresh":false}`); status != http.StatusCreated {
		t.Fatalf("register %s: %d %v", gone, status, body)
	}
	if err := os.Remove(filepath.Join(folder.work, filepath.FromSlash(gone))); err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	store := folder.store
	_, work := folder.serve(http.MethodGet, "/api/v1/storage/work", "")
	id, err := extid.ParseStorageID(work["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	binding, err := store.InventoryListingBinding(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	reads := listingread.New(store, listingread.Options{})
	t.Cleanup(func() { _ = reads.Close() })
	multi, writer, observer, err := listingread.ResolveVersionObserverForTest(ctx, reads.Resolver("test"), id, binding)
	if err != nil {
		t.Fatal(err)
	}
	if closer, ok := multi.(interface{ Close() error }); ok {
		t.Cleanup(func() { _ = closer.Close() })
	}
	inUse, ok, err := store.InventoryInUse(ctx, id)
	if err != nil || !ok {
		t.Fatalf("inventory in use = %v, %v", ok, err)
	}
	if captured, err := writer.CaptureRange(ctx, id, "top", inUse, storage.CaptureWhole); err != nil || !captured {
		t.Fatalf("CaptureRange = %v, %v (declined: %v)", captured, err, observer.Declined())
	}
	if !slices.Equal(observer.ArmedLeftOut(), []string{folder.ownOutput + "/"}) {
		t.Fatal("the capture does not leave the inventory's folder out")
	}
	observer.SpoilBaseManifest(strings.Repeat("0", 64))

	results, err := multi.ObserveMany(ctx, reconcile.Target{Path: "top"}, []string{"top", folder.ownOutput, gone}, reconcile.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if observer.ArmedPrepared() {
		t.Fatal("swath wrote a version of the read")
	}
	for _, result := range results {
		if result.LeftOutByDesign {
			t.Fatalf("%s was left out by design by a plain walk", result.Path)
		}
	}
	if !results[2].Meaningful || results[2].Result.Kind != reconcile.KindAbsent {
		t.Fatalf("%s = %+v, want it absent", gone, results[2])
	}
}
