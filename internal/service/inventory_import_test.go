// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

func TestCanonicalImportLocation(t *testing.T) {
	root := t.TempDir()
	run := filepath.Join(root, "swath", "run")
	for location, want := range map[string]string{
		run + "/":                run,
		root + "//swath/./run":   run,
		"s3://inventories/run":   "s3://inventories/run/",
		"gs://inventories/run/":  "gs://inventories/run/",
		"s3://inventories":       "s3://inventories/",
		"s3://inventories/a%20b": "s3://inventories/a%20b/",
	} {
		got, err := storage.ImportLocation(location)
		if err != nil || got != want {
			t.Fatalf("%q = (%q, %v), want %q", location, got, err, want)
		}
	}
}

// TestImportLeavesListingsInTheManagedStoreAlone checks both storages'
// folders. A refused import leaves every path in the store in place.
func TestImportLeavesListingsInTheManagedStoreAlone(t *testing.T) {
	ctx := t.Context()
	selected := openV1Record(t)
	bucket := selected.swathTestBucket(t, "fixture-bucket")
	other := selected.swathTestBucket(t, "other-bucket")
	store := selected.home.InventoriesDirectory()
	for _, owner := range []string{bucket.ID, other.ID} {
		folder := filepath.Join(store, owner, "copied-run")
		if err := os.MkdirAll(filepath.Dir(folder), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.CopyFS(folder, os.DirFS(swathFixture(t, s3Fixture))); err != nil {
			t.Fatal(err)
		}
		before := storeFiles(t, store)
		_, err := selected.importInventory(ctx, bucket.ID, apiv1.ImportInventoryRequest{Location: folder + "/"})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory || refusal.Details()["reason"] != "in_varve_store" || refusal.Details()["location"] != folder {
			t.Fatalf("import from %s = %v", folder, err)
		}
		if after := storeFiles(t, store); !reflect.DeepEqual(after, before) {
			t.Fatalf("refused import changed the store: %q, want %q", after, before)
		}
	}
}

// storeFiles lists every path under store.
func storeFiles(t *testing.T, store string) []string {
	t.Helper()
	var paths []string
	if err := filepath.WalkDir(store, func(path string, _ fs.DirEntry, err error) error {
		paths = append(paths, path)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return paths
}

// TestPuttingAnInventoryInUseRefreshesTheRegisteredPaths covers the step a
// person expects of a listing: once its inventory is in use, the record's
// registered paths carry what it lists, without a separate refresh.
func TestPuttingAnInventoryInUseRefreshesTheRegisteredPaths(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id := selected.gcsTestBucket(t, false)
	expected := loadFixtureExpectation(t, gcsFixture)

	before, err := selected.path(ctx, id.ID, "")
	if err != nil || before.Observation != nil {
		t.Fatalf("root before any inventory = (%+v, %v)", before, err)
	}

	dataset := copySwathTestDataset(t, swathFixture(t, gcsFixture))
	if _, err := selected.importInventory(ctx, id.ID, apiv1.ImportInventoryRequest{Location: dataset}); err != nil {
		t.Fatal(err)
	}
	root, err := selected.path(ctx, id.ID, "")
	if err != nil || root.Observation == nil || root.Observation.Subtree == nil || root.Observation.Subtree.FileCount != expected.Rows || root.Observation.Subtree.SizeBytes == nil || *root.Observation.Subtree.SizeBytes != expected.Bytes {
		t.Fatalf("root after the import = (%+v, %v), want %d objects and %d bytes", root, err, expected.Rows, expected.Bytes)
	}
	if root.Observation.Source != apiv1.SourceInventory {
		t.Fatalf("observation source = %v", root.Observation.Source)
	}

	// Importing without putting the listing in use leaves the root unobserved.
	other, err := selected.addStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: newStorageSettings(apiv1.NewGCSBucket{Bucket: "other-bucket"})})
	if err != nil {
		t.Fatal(err)
	}
	setSwathSourceBucket(t, dataset, "other-bucket")

	if _, err := selected.importInventory(ctx, other.Storage.ID, apiv1.ImportInventoryRequest{Location: dataset, Use: new(false)}); err != nil {
		t.Fatal(err)
	}
	if unrefreshed, err := selected.path(ctx, other.Storage.ID, ""); err != nil || unrefreshed.Observation != nil {
		t.Fatalf("root after import with use disabled = (%+v, %v)", unrefreshed, err)
	}
}

// TestRegisteringAPathOnABucketWithAnInventoryFillsItsFigures covers a
// registration that needs no refresh: the inventory in use already has the
// path's size and count, and a path it does not have is left unobserved
// instead of reported missing.
func TestRegisteringAPathOnABucketWithAnInventoryFillsItsFigures(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id := selected.gcsTestBucket(t, false)
	if _, err := selected.importInventory(ctx, id.ID, apiv1.ImportInventoryRequest{Location: copySwathTestDataset(t, swathFixture(t, gcsFixture))}); err != nil {
		t.Fatal(err)
	}

	if _, err := selected.register(ctx, id.ID, apiv1.CreatePathRequest{Path: "a/"}); err != nil {
		t.Fatal(err)
	}
	listed, err := selected.path(ctx, id.ID, "a/")
	if err != nil || listed.Observation == nil || listed.Observation.Subtree == nil || listed.Observation.Subtree.FileCount != 4 || listed.Observation.Subtree.SizeBytes == nil || *listed.Observation.Subtree.SizeBytes != 115 {
		t.Fatalf("a path in the inventory after registration = (%+v, %v), want 4 objects and 115 bytes", listed, err)
	}

	if _, err := selected.register(ctx, id.ID, apiv1.CreatePathRequest{Path: "created-after-the-listing/"}); err != nil {
		t.Fatal(err)
	}
	newer, err := selected.path(ctx, id.ID, "created-after-the-listing/")
	if err != nil || newer.Observation != nil {
		t.Fatalf("a path newer than the inventory after registration = (%+v, %v), want it unobserved", newer, err)
	}
}
