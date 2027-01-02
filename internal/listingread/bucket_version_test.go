// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

type bucketRecord struct {
	swathtest.BucketRecord
	limits listingread.TestLimits
}

func newBucketRecord(t *testing.T, objects map[string]testobjectstore.Object, registered ...string) bucketRecord {
	t.Helper()
	var limits listingread.TestLimits
	return bucketRecord{
		BucketRecord: swathtest.NewBucketRecord(t, openBackendWithLimits(&limits), objects, registered...),
		limits:       limits,
	}
}

// TestBucketPrefixRefreshDeclinesAReadThatLeftSomethingOut: a read of a
// prefix that says it left something out takes no version, though swath
// wrote one during its walk, and the observer says why (errReadNotWhole).
// No walk of a Bucket that swath writes in whole leaves anything out
// today, so the read says it here; a walk swath refused before it wrote
// anything is TestBucketPrefixRefreshFallsBackToFiguresAlone's.
func TestBucketPrefixRefreshDeclinesAReadThatLeftSomethingOut(t *testing.T) {
	record := newBucketRecord(t, swathtest.LakeObjects(), "a/", "a/b/")
	record.Store.Put("a/b/more", 53, "STANDARD")
	before := record.Handle(t)
	files := swathtest.FolderFiles(t, before.Location)

	prepared, observer := driveVersion(t, &listerRecord{ListerRecord: record.Lister, limits: record.limits}, record.ID, "a/b/", nil, func(read *storage.PathRead) { read.LeftOut = true })
	if prepared != nil || !listingread.IsReadNotWholeErr(observer.Declined()) {
		t.Fatalf("drive = (%v, declined %v), want it declined for read not whole", prepared, observer.Declined())
	}
	if written, manifests := swathtest.Added(files, swathtest.FolderFiles(t, before.Location)); manifests != 1 {
		t.Fatalf("swath added %v, %d of them manifests, want the manifest of one version written and then declined", written, manifests)
	}
	if after := record.Handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
	}
}

// TestBucketNamePageOfAVersionThatLostAFile deletes the file of rows a
// prefix refresh wrote, which opening the version does not check: a page
// above that prefix reads its own names elsewhere, needs the file to size
// the prefix, and is refused as any read of a damaged listing is.
func TestBucketNamePageOfAVersionThatLostAFile(t *testing.T) {
	record := newBucketRecord(t, swathtest.LakeObjects(), "a/b/")
	record.Store.Put("a/b/more", 53, "STANDARD")
	record.Refresh(t, "a/b/")
	if err := os.RemoveAll(filepath.Join(record.Handle(t).Location, "patches")); err != nil {
		t.Fatal(err)
	}

	_, err := record.Lister.Backend.Explore.ListEntries(t.Context(), record.ID, "", explore.EntriesRequest{Limit: 10})
	swathtest.AssertUnusableInventory(t, err)
}
