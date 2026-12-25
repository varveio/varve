// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"os"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// fixtureHandle admits a local dataset of "fixture-bucket" and returns the
// handle attachment would store for it.
func fixtureHandle(t *testing.T, directory string) storage.InventoryHandleRecord {
	t.Helper()
	listing, err := openSwathListing(context.Background(), directory, bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), DatasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listing.Close() }()
	return storage.InventoryHandleRecord{Location: directory, PublishedAt: listing.published, ManifestSHA256: listing.manifest}
}

// dirSource reads a local dataset as a reader Source, so a test can wrap it.
type dirSource struct {
	root *os.Root
}

func (source dirSource) Open(_ context.Context, name string) (seekparquet.SourceFile, error) {
	file, err := source.root.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return sizedFile{File: file, size: info.Size()}, nil
}

// openFolderImport opens the listing in folder by its manifest, as a commit
// opens a received one.
func openFolderImport(ctx context.Context, folder string, limits seekparquet.Limits) (*swathListing, func(), error) {
	opened, err := OpenImportFolder(ctx, folder)
	if err != nil {
		return nil, nil, err
	}
	return openFolderManifest(ctx, opened, importOptions(limits))
}

// checkInventory prepares a fixture handle without putting an inventory in
// use, through the admission of a listing opened for browsing
// (openSwathListing), whose refusals this package's admission tests
// assert. service's checkInventory prepares its handles through the
// exported import instead (Reads.Importer).
func checkInventory(ctx context.Context, binding storage.RefreshBinding, location string) (storage.InventoryHandleRecord, error) {
	source, err := bindingInventorySource(binding)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	listing, err := openSwathListing(ctx, location, source, DatasetReads{})
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	defer func() { _ = listing.Close() }()

	snapshot, err := listing.snapshot()
	if err != nil {
		return storage.InventoryHandleRecord{}, swathOpenError(ctx, err)
	}

	handle := storage.InventoryHandleRecord{Location: location, PublishedAt: listing.published, ManifestSHA256: listing.manifest, Snapshot: snapshot}
	handle.Space, err = newRefreshObserverResolver("test", nil, resolverOptions{}).ListingSpace(ctx, handle)
	return handle, err
}

// attachBucketHandle records the dataset at location as an external
// inventory and puts it in use on id, returning the stored handle.
func attachBucketHandle(ctx context.Context, databasePath string, id extid.StorageID, location string) (storage.InventoryHandleRecord, error) {
	store, err := sqlite.Open(ctx, databasePath)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	defer func() { _ = store.Close() }()

	binding, err := store.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	handle, err := checkInventory(ctx, binding, location)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	return swathtest.RecordInUse(ctx, store, id, handle)
}

type sizedFile struct {
	*os.File
	size int64
}

func (file sizedFile) Size() int64 {
	return file.size
}

func folderAt(path string) func() (*os.Root, error) {
	return func() (*os.Root, error) { return os.OpenRoot(path) }
}

func swathFixtureKeys(t *testing.T, directory string) []string {
	t.Helper()
	var keys []string
	for _, object := range swathtest.Objects(t, directory) {
		keys = append(keys, string(object.Key))
	}
	return keys
}
