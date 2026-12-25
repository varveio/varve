// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestRemoteInventoryAttachmentPinsAcrossRestart attaches a remote dataset,
// which records the pins of its manifest and every part, browses it again
// from a restarted backend over the same bytes, and refuses it once the
// manifest or a part is replaced, until it is attached again.
func TestRemoteInventoryAttachmentPinsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	remote := swathtest.ServeS3(t, directory)

	home := Home(t.TempDir())
	database := home.DatabasePath()
	backend, closeClient, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	selected := backend.Explore
	defer func() { _ = closeClient() }()
	id := swathtest.StorageIDOf(t, v1Over(t, backend, home).SwathTestBucket(t, "fixture-bucket"))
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
	if heads := remote.HeadCount(); heads != 0 {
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
		remote.Replace(name, nil, `"replacement"`)
		freshBackend, closeFresh, err := OpenBackend(ctx, home, "test")
		if err != nil {
			t.Fatal(err)
		}
		_, err = freshBackend.Explore.ListEntries(ctx, id, prefix, explore.EntriesRequest{Limit: 1000})
		_ = closeFresh()
		swathtest.AssertUnusableInventory(t, err)
		kept, _, err := store.GetInventoryHandle(ctx, id)
		if err != nil || string(kept.Snapshot) != string(original.Snapshot) {
			t.Fatalf("refusal of a replaced %s changed the pins = (%s, %v)", name, kept.Snapshot, err)
		}
		remote.Replace(name, nil, `"original"`)
	}

	// Opening checks no part again: with one part replaced, a fresh open
	// still answers from another, whose pinned version is unchanged.
	remote.Replace("data/part-00001.parquet", nil, `"replacement"`)
	freshBackend, closeFresh, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	untouched, err := freshBackend.Explore.ListEntries(ctx, id, "a/", page)
	_ = closeFresh()
	if err != nil || !reflect.DeepEqual(first.Items, untouched.Items) {
		t.Fatalf("contents of an unchanged part beside a replaced one = (%+v, %v)", untouched, err)
	}
	remote.Replace("data/part-00001.parquet", nil, `"original"`)

	// Attaching the same bytes stored again as a new version records new
	// pins, and the dataset reads again under them.
	remote.Replace("data/part-00001.parquet", nil, `"replacement"`)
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
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	home := Home(t.TempDir())
	database := home.DatabasePath()
	backend, closeClient, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	selected := backend.Explore
	defer func() { _ = closeClient() }()
	id := swathtest.StorageIDOf(t, v1Over(t, backend, home).SwathTestBucket(t, "fixture-bucket"))
	location := "s3://datasets/run/"
	if _, err := attachBucketHandle(ctx, database, id, location); err != nil {
		t.Fatal(err)
	}

	browse := func() int {
		t.Helper()
		before := remote.PartReads()
		if _, err := selected.ListEntries(ctx, id, "a/", explore.EntriesRequest{Limit: 50}); err != nil {
			t.Fatal(err)
		}
		return remote.PartReads() - before
	}
	cold := browse()
	requests, heads := remote.RequestCount(), remote.HeadCount()
	if revisit := browse(); revisit != 0 {
		t.Fatalf("revisited page read %d part ranges, want none", revisit)
	}
	if requests, heads = remote.RequestCount()-requests, remote.HeadCount()-heads; requests != 1 || heads != 1 {
		t.Fatalf("revisited page made %d requests, %d of them HEAD, want one HEAD that proves the manifest's pin", requests, heads)
	}

	// The open inventory is refused once its manifest is replaced.
	remote.Replace("manifest.json", nil, `"manifest-v1b"`)
	_, err = selected.ListEntries(ctx, id, "a/", explore.EntriesRequest{Limit: 50})
	swathtest.AssertUnusableInventory(t, err)

	remote.Replace("manifest.json", nil, `"manifest-v2"`)
	if _, err := attachBucketHandle(ctx, database, id, location); err != nil {
		t.Fatal(err)
	}
	if reopened := browse(); reopened >= cold {
		t.Fatalf("page after a reopen read %d part ranges, cold %d: the byte cache did not survive the reopen", reopened, cold)
	}
}

// TestRemoteInventoryRechecksOnItsOwnConnection browses a remote inventory
// and revisits the page many times: each revisit proves the manifest with
// one metadata request on the connection the inventory already has, and
// opens no connection of its own.
func TestRemoteInventoryRechecksOnItsOwnConnection(t *testing.T) {
	ctx := context.Background()
	t.Setenv("AWS_CA_BUNDLE", "")
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	home := Home(t.TempDir())
	backend, closeClient, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeClient() }()
	id := swathtest.StorageIDOf(t, v1Over(t, backend, home).SwathTestBucket(t, "fixture-bucket"))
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
	connections, heads := remote.ConnectionCount(), remote.HeadCount()
	for range 10 {
		browse()
	}
	if opened, rechecked := remote.ConnectionCount()-connections, remote.HeadCount()-heads; opened != 0 || rechecked != 10 {
		t.Errorf("10 revisits opened %d connections and made %d metadata requests, want none and 10", opened, rechecked)
	}
}
