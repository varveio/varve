// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// TestStoredBytesAreReadWithTheReadsLimits measures a managed inventory
// with reads built with no limits, and with a manifest limit of one byte
// (listingread.Options.Datasets): the first measures it, and the second
// leaves its size unknown.
func TestStoredBytesAreReadWithTheReadsLimits(t *testing.T) {
	home, storageID, inventory, digest := managedInventory(t)
	for _, limits := range []seekparquet.Limits{{}, {ManifestBytes: 1}} {
		reads := listingread.New(nil, listingread.Options{Datasets: listingread.DatasetReads{Limits: limits}})
		runner := newRunner(t, Options{Home: home, Reads: reads, StopAllowance: time.Second})
		size := runner.InventoryStoredBytes(t.Context(), storageID, inventory, digest)
		if (size == nil) != (limits != seekparquet.Limits{}) {
			t.Errorf("stored bytes with limits %+v = %v", limits, size)
		}
	}
}

// TestStoredBytesAreAReadTheReadsAdmit measures a managed inventory with
// reads whose admission refuses (listingread.Options.Admit): its size is
// unknown.
func TestStoredBytesAreAReadTheReadsAdmit(t *testing.T) {
	home, storageID, inventory, digest := managedInventory(t)
	refuse := storage.ReadAdmission(func(context.Context) (context.Context, func(), error) {
		return nil, nil, errors.New("not admitted")
	})
	reads := listingread.New(nil, listingread.Options{Admit: refuse})
	runner := newRunner(t, Options{Home: home, Reads: reads, StopAllowance: time.Second})
	if size := runner.InventoryStoredBytes(t.Context(), storageID, inventory, digest); size != nil {
		t.Fatalf("stored bytes of a read not admitted = %d, want unknown", *size)
	}
}

// managedInventory is a home with one managed inventory of a Bucket, a
// listing of swathtest.S3Objects: the home, the storage, the inventory and
// its manifest's digest.
func managedInventory(t *testing.T) (string, extid.StorageID, extid.Payload, string) {
	t.Helper()
	home := t.TempDir()
	storageID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	inventory := extid.Payload{2}
	location := filepath.Join(home, inventoriesFolder, storageID.String(), extid.NewInventoryID(inventory).String())
	if err := os.CopyFS(location, os.DirFS(swathtest.Dataset(t, swathtest.S3Objects))); err != nil {
		t.Fatal(err)
	}
	dataset, err := reader.OpenDir(t.Context(), location, seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	digest := listingread.ManifestSHA256(dataset.Metadata())
	_ = dataset.Close()
	return home, storageID, inventory, digest
}

// TestStoredBytesWithHomeFolderStaysBoundAfterRename verifies
// InventoryStoredBytes works when Home is empty (only HomeFolder set) and
// stays bound to the held folder after the home directory is renamed and
// replaced by a symlink on disk.
func TestStoredBytesWithHomeFolderStaysBoundAfterRename(t *testing.T) {
	homeDir, storageID, inventory, digest := managedInventory(t)
	wantSize := newRunner(t, Options{Home: homeDir, Reads: listingread.New(nil, listingread.Options{}), StopAllowance: time.Second}).
		InventoryStoredBytes(t.Context(), storageID, inventory, digest)
	if wantSize == nil || *wantSize <= 0 {
		t.Fatalf("baseline InventoryStoredBytes = %v, want positive size", wantSize)
	}

	held, err := localfs.OpenFolder(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	movedDir := homeDir + "-moved"
	decoyDir := t.TempDir()
	if err := os.Rename(homeDir, movedDir); err != nil {
		t.Fatalf("rename homeDir: %v", err)
	}
	testtemp.DirectoryLink(t, decoyDir, homeDir)

	runner := newRunner(t, Options{
		Home:          "",
		HomeFolder:    held,
		Reads:         listingread.New(nil, listingread.Options{}),
		StopAllowance: time.Second,
	})
	gotSize := runner.InventoryStoredBytes(t.Context(), storageID, inventory, digest)
	if gotSize == nil || *gotSize != *wantSize {
		t.Fatalf("InventoryStoredBytes with HomeFolder after rename = %v, want %d", gotSize, *wantSize)
	}
}
