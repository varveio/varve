// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// TestRemoteInventoryAttachmentPinsAcrossRestart attaches a remote dataset,
// which records the pins of its manifest and every part, browses it again
// from a restarted backend over the same bytes, and refuses it once the
// manifest or a part is replaced, until it is attached again.
func TestRemoteInventoryAttachmentPinsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	directory := swathFixture(t, s3Fixture)
	remote := serveSwathFixture(t, directory)

	home := Home(t.TempDir())
	database := home.DatabasePath()
	backend, closeClient, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	selected := backend.Explore
	defer func() { _ = closeClient() }()
	id := storageIDOf(t, v1Over(t, backend, home).swathTestBucket(t, "fixture-bucket"))
	location := "s3://datasets/run/"
	if _, err := attachBucketHandle(ctx, database, id, location); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	original, found, err := store.GetInventoryHandle(ctx, id)
	if err != nil || !found || strings.Contains(string(original.Snapshot), "fixture-secret") {
		t.Fatalf("persistent pins = (%+v, %t, %v)", original, found, err)
	}
	var snapshot struct {
		Objects map[string]json.RawMessage `json:"objects"`
	}
	if err := json.Unmarshal(original.Snapshot, &snapshot); err != nil {
		t.Fatal(err)
	}
	pinned := slices.Sorted(func(yield func(string) bool) {
		for name := range snapshot.Objects {
			if !yield(name) {
				return
			}
		}
	})
	if !reflect.DeepEqual(pinned, []string{"data/part-00000.parquet", "data/part-00001.parquet", "manifest.json"}) {
		t.Fatalf("pinned files = %q, want the manifest and every part", pinned)
	}
	if heads := remote.headCount(); heads != 0 {
		t.Fatalf("attachment made %d HEAD requests, want the manifest read whole and parts opened at their manifest sizes", heads)
	}

	page := explore.EntriesRequest{Limit: 1}
	first, err := selected.ListEntries(ctx, id, "a/", page)
	if err != nil || len(first.Items) != 1 || first.NextCursor == nil {
		t.Fatalf("remote prefix contents = (%+v, %v)", first, err)
	}
	if err := closeClient(); err != nil {
		t.Fatal(err)
	}
	backend, closeClient, err = OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	selected = backend.Explore
	restarted, err := selected.ListEntries(ctx, id, "a/", page)
	if err != nil || !reflect.DeepEqual(first.Items, restarted.Items) || restarted.Source != storage.EntrySourceInventory {
		t.Fatalf("restarted contents = (%+v, %v)", restarted, err)
	}
	root, err := store.GetRegisteredPath(ctx, id.Owner(), "")
	if err != nil || root.Observation != nil {
		t.Fatalf("attachment published observations = (%+v, %v)", root, err)
	}

	// A replaced manifest is refused by a fresh open with the recorded pins,
	// and a replaced part by the read that touches it, the root's page,
	// which reads the keys after "bulk/" and sums "bulk/"; neither replaces
	// the pins. A fresh open reads no part it is not asked for.
	for name, prefix := range map[string]string{"manifest.json": "a/", "data/part-00001.parquet": ""} {
		remote.replace(name, nil, `"replacement"`)
		freshBackend, closeFresh, err := OpenBackend(ctx, home, "test")
		if err != nil {
			t.Fatal(err)
		}
		_, err = freshBackend.Explore.ListEntries(ctx, id, prefix, explore.EntriesRequest{Limit: 1000})
		_ = closeFresh()
		assertRefusedHandle(t, err)
		kept, _, err := store.GetInventoryHandle(ctx, id)
		if err != nil || string(kept.Snapshot) != string(original.Snapshot) {
			t.Fatalf("refusal of a replaced %s changed the pins = (%s, %v)", name, kept.Snapshot, err)
		}
		remote.replace(name, nil, `"original"`)
	}

	// Opening checks no part again: with one part replaced, a fresh open
	// still answers from another, whose pinned version is unchanged.
	remote.replace("data/part-00001.parquet", nil, `"replacement"`)
	freshBackend, closeFresh, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	untouched, err := freshBackend.Explore.ListEntries(ctx, id, "a/", page)
	_ = closeFresh()
	if err != nil || !reflect.DeepEqual(first.Items, untouched.Items) {
		t.Fatalf("contents of an unchanged part beside a replaced one = (%+v, %v)", untouched, err)
	}
	remote.replace("data/part-00001.parquet", nil, `"original"`)

	// Attaching the same bytes stored again as a new version records new
	// pins, and the dataset reads again under them.
	remote.replace("data/part-00001.parquet", nil, `"replacement"`)
	if _, err := attachBucketHandle(ctx, database, id, location); err != nil {
		t.Fatal(err)
	}
	updated, _, err := store.GetInventoryHandle(ctx, id)
	if err != nil || updated.ManifestSHA256 != original.ManifestSHA256 || string(updated.Snapshot) == string(original.Snapshot) {
		t.Fatalf("same manifest new pins = (%+v, %v)", updated, err)
	}
	if _, err := selected.ListEntries(ctx, id, "a/", page); err != nil {
		t.Fatalf("reattached dataset = %v", err)
	}
	_ = closeClient()
}

// TestRemoteInventoryReadsStayWarm browses a remote inventory, revisits the
// page, and browses it again after a re-attach of the same parts reopens
// the run: the revisit reads no part and proves the manifest's pin with one
// metadata request, a replaced manifest refuses the open inventory, and the
// reopen reads only what proves each part's pinned version, the rest coming
// from the Bucket's byte cache.
func TestRemoteInventoryReadsStayWarm(t *testing.T) {
	ctx := context.Background()
	remote := serveSwathFixture(t, swathFixture(t, s3Fixture))
	home := Home(t.TempDir())
	database := home.DatabasePath()
	backend, closeClient, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	selected := backend.Explore
	defer func() { _ = closeClient() }()
	id := storageIDOf(t, v1Over(t, backend, home).swathTestBucket(t, "fixture-bucket"))
	location := "s3://datasets/run/"
	if _, err := attachBucketHandle(ctx, database, id, location); err != nil {
		t.Fatal(err)
	}

	browse := func() int {
		t.Helper()
		before := remote.partReads()
		if _, err := selected.ListEntries(ctx, id, "a/", explore.EntriesRequest{Limit: 50}); err != nil {
			t.Fatal(err)
		}
		return remote.partReads() - before
	}
	cold := browse()
	requests, heads := remote.requestCount(), remote.headCount()
	if revisit := browse(); revisit != 0 {
		t.Fatalf("revisited page read %d part ranges, want none", revisit)
	}
	if requests, heads = remote.requestCount()-requests, remote.headCount()-heads; requests != 1 || heads != 1 {
		t.Fatalf("revisited page made %d requests, %d of them HEAD, want one HEAD that proves the manifest's pin", requests, heads)
	}

	// The open inventory is refused once its manifest is replaced.
	remote.replace("manifest.json", nil, `"manifest-v1b"`)
	_, err = selected.ListEntries(ctx, id, "a/", explore.EntriesRequest{Limit: 50})
	assertRefusedHandle(t, err)

	remote.replace("manifest.json", nil, `"manifest-v2"`)
	if _, err := attachBucketHandle(ctx, database, id, location); err != nil {
		t.Fatal(err)
	}
	if reopened := browse(); reopened >= cold {
		t.Fatalf("page after a reopen read %d part ranges, cold %d: the byte cache did not survive the reopen", reopened, cold)
	}
}

// TestInventoryReplacementPreservesLeasedRemoteRead replaces a remote
// inventory while a leased read is in flight: the read completes on the
// retired entry, and the final release closes it.
func TestInventoryReplacementPreservesLeasedRemoteRead(t *testing.T) {
	directory := swathFixture(t, s3Fixture)
	remote := serveSwathFixture(t, directory)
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

	remote.setBlocking(true)
	readDone := make(chan error, 1)
	go func() {
		_, err := lease.listing.dataset.SeekParquet().List(ctx, seekparquet.ListQuery{Prefix: []byte("bulk/"), Delimiter: '/', Limit: 1, Columns: []string{"size"}}, nil)
		readDone <- err
	}()
	select {
	case <-remote.held:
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

	remote.setBlocking(false)
	close(remote.hold)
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
	listing, err := openSwathListing(ctx, location, bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), datasetReads{})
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
	remote := serveSwathFixture(t, swathFixture(t, s3Fixture))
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

	remote.replace("data/part-00001.parquet", nil, `"replacement"`)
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
	directory := swathFixture(t, s3Fixture)
	remote := serveSwathFixture(t, directory)
	remote.version = "null"
	handle := remoteFixtureHandle(ctx, t, "s3://datasets/run/")
	if strings.Contains(string(handle.Snapshot), `"identity":"null"`) {
		t.Fatalf("snapshot %s pins the shared null version id", handle.Snapshot)
	}

	data, err := os.ReadFile(filepath.Join(directory, "data", "part-00001.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	remote.replace("data/part-00001.parquet", slices.Clone(data), `"overwritten"`)
	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })
	_, err = source.ListBucketChildren(ctx, storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}, explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 10})
	assertRefusedHandle(t, err)
}

// TestRemoteInventoryRechecksOnItsOwnConnection browses a remote inventory
// and revisits the page many times: each revisit proves the manifest with
// one metadata request on the connection the inventory already has, and
// opens no connection of its own.
func TestRemoteInventoryRechecksOnItsOwnConnection(t *testing.T) {
	ctx := context.Background()
	t.Setenv("AWS_CA_BUNDLE", "")
	remote := serveSwathFixture(t, swathFixture(t, s3Fixture))
	home := Home(t.TempDir())
	backend, closeClient, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeClient() }()
	id := storageIDOf(t, v1Over(t, backend, home).swathTestBucket(t, "fixture-bucket"))
	if _, err := attachBucketHandle(ctx, home.DatabasePath(), id, "s3://datasets/run/"); err != nil {
		t.Fatal(err)
	}
	browse := func() {
		t.Helper()
		if _, err := backend.Explore.ListEntries(ctx, id, "a/", explore.EntriesRequest{Limit: 50}); err != nil {
			t.Fatal(err)
		}
	}

	browse()
	connections, heads := remote.connectionCount(), remote.headCount()
	for range 10 {
		browse()
	}
	if opened, rechecked := remote.connectionCount()-connections, remote.headCount()-heads; opened != 0 || rechecked != 10 {
		t.Errorf("10 revisits opened %d connections and made %d metadata requests, want none and 10", opened, rechecked)
	}
}
