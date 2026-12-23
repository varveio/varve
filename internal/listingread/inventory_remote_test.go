// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestInventoryReplacementPreservesLeasedRemoteRead replaces a remote
// inventory while a leased read is in flight: the read completes on the
// retired entry, and the final release closes it.
func TestInventoryReplacementPreservesLeasedRemoteRead(t *testing.T) {
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	remote := swathtest.ServeS3(t, directory)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	handle := remoteFixtureHandle(ctx, t, "s3://datasets/run/")
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	browser := &inventoryBrowser{open: make(map[string]*inventoryEntry)}
	defer func() { _ = browser.Close() }()
	lease, err := browser.acquire(ctx, bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), id, handle)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.release()
	reused, err := browser.acquire(ctx, bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), id, handle)
	if err != nil || reused.listing != lease.listing {
		t.Fatalf("second acquire = (%v, %v), want the open inventory", reused, err)
	}
	reused.release()

	remote.SetBlocking(true)
	readDone := make(chan error, 1)
	go func() {
		_, err := lease.listing.dataset.SeekParquet().List(ctx, seekparquet.ListQuery{Prefix: []byte("bulk/"), Delimiter: '/', Limit: 1, Columns: []string{"size"}}, nil)
		readDone <- err
	}()
	select {
	case <-remote.Held():
	case <-ctx.Done():
		t.Fatal("leased remote read did not start")
	}

	local := fixtureHandle(t, directory)
	replacement, err := browser.acquire(ctx, bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), id, local)
	if err != nil {
		t.Fatalf("replacement = %v", err)
	}
	defer replacement.release()
	if browser.openCount() != 1 || replacement.location != directory {
		t.Fatalf("current inventory = %d, %q", browser.openCount(), replacement.location)
	}
	select {
	case err := <-readDone:
		t.Fatalf("replacement ended the leased read: %v", err)
	default:
	}

	remote.SetBlocking(false)
	remote.Release()
	if err := <-readDone; err != nil {
		t.Fatalf("leased read after replacement = %v", err)
	}
	if file, err := lease.listing.objects.Open(ctx, "manifest.json"); err != nil {
		t.Fatalf("retired entry closed before release: %v", err)
	} else {
		_ = file.Close()
	}

	lease.release()
	if _, err := lease.listing.objects.Open(ctx, "manifest.json"); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("retired entry after final release = %v, want closed", err)
	}
	if _, err := lease.listing.dataset.SeekParquet().List(ctx, seekparquet.ListQuery{Limit: 1}, nil); !errors.Is(err, seekparquet.ErrClosed) {
		t.Fatalf("retired dataset after final release = %v, want closed", err)
	}
}

// remoteFixtureHandle admits a remote dataset once to record the handle that
// attachment would store for it.
func remoteFixtureHandle(ctx context.Context, t *testing.T, location string) storage.InventoryHandleRecord {
	t.Helper()
	listing, err := openSwathListing(ctx, location, bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), DatasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	defer listing.Close()
	snapshot, err := listing.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return storage.InventoryHandleRecord{Location: location, PublishedAt: listing.published, ManifestSHA256: listing.manifest, Snapshot: snapshot}
}

// TestWarmRemoteInventoryRefusesAReplacedPart replaces a part under an open
// remote inventory: the next page that reads it from storage is refused with
// the recovery, as a refresh is, and the inventory is evicted.
func TestWarmRemoteInventoryRefusesAReplacedPart(t *testing.T) {
	ctx := context.Background()
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	if _, err := attachBucketHandle(ctx, harness.database, id, "s3://datasets/run/"); err != nil {
		t.Fatal(err)
	}
	if _, err := contentsPage(harness, id, "a/c/", 10, nil); err != nil {
		t.Fatal(err)
	}
	if harness.source.inventories.openCount() != 1 {
		t.Fatal("the first page left no open inventory")
	}

	remote.Replace("data/part-00001.parquet", nil, `"replacement"`)
	_, err := contentsPage(harness, id, "deep/", 10, nil)
	assertRefusedHandleCause(t, err, "data/part-00001.parquet", "object changed")
	if count := harness.source.inventories.openCount(); count != 0 {
		t.Fatalf("open inventories after a refused read = %d, want the inventory evicted", count)
	}
}

// TestSuspendedVersioningOverwriteIsRefused reopens an inventory from a
// bucket whose versioning is suspended, where every object's version id is
// "null": a part overwritten with bytes of the same size and a new ETag is
// refused with the recovery.
func TestSuspendedVersioningOverwriteIsRefused(t *testing.T) {
	ctx := context.Background()
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	remote := swathtest.ServeS3(t, directory)
	remote.Version = "null"
	handle := remoteFixtureHandle(ctx, t, "s3://datasets/run/")
	if strings.Contains(string(handle.Snapshot), `"identity":"null"`) {
		t.Fatalf("snapshot %s pins the shared null version id", handle.Snapshot)
	}

	data, err := os.ReadFile(filepath.Join(directory, "data", "part-00001.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	remote.Replace("data/part-00001.parquet", slices.Clone(data), `"overwritten"`)
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })
	_, err = source.ListBucketChildren(ctx, storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}, explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 10})
	swathtest.AssertRefusedHandle(t, err)
}
