// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

// TestPuttingAnInventoryInUseRefreshesTheRegisteredPaths covers the step a
// person expects of a listing: once its inventory is in use, the record's
// registered paths carry what it lists, without a separate refresh.
func TestPuttingAnInventoryInUseRefreshesTheRegisteredPaths(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id := selected.gcsTestBucket(t, false)
	expected := swathtest.LoadExpectation(t, swathtest.GCSObjects)

	before, err := selected.Path(ctx, id.ID, "")
	if err != nil || before.Observation != nil {
		t.Fatalf("root before any inventory = (%+v, %v)", before, err)
	}

	dataset := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	if _, err := selected.ImportListing(ctx, id.ID, swathtest.Import{Location: dataset}); err != nil {
		t.Fatal(err)
	}
	root, err := selected.Path(ctx, id.ID, "")
	if err != nil || root.Observation == nil || root.Observation.Subtree == nil || root.Observation.Subtree.FileCount != expected.Rows || root.Observation.Subtree.SizeBytes == nil || *root.Observation.Subtree.SizeBytes != expected.Bytes {
		t.Fatalf("root after the import = (%+v, %v), want %d objects and %d bytes", root, err, expected.Rows, expected.Bytes)
	}
	if root.Observation.Source != apiv1.SourceInventory {
		t.Fatalf("observation source = %v", root.Observation.Source)
	}

	// Importing without putting the listing in use leaves the root unobserved.
	other, err := selected.AddStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: swathtest.NewStorageSettings(apiv1.NewGCSBucket{Bucket: "other-bucket"})})
	if err != nil {
		t.Fatal(err)
	}
	swathtest.SetSourceBucket(t, dataset, "other-bucket")

	if _, err := selected.ImportListing(ctx, other.Storage.ID, swathtest.Import{Location: dataset, Use: new(false)}); err != nil {
		t.Fatal(err)
	}
	if unrefreshed, err := selected.Path(ctx, other.Storage.ID, ""); err != nil || unrefreshed.Observation != nil {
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
	if _, err := selected.ImportListing(ctx, id.ID, swathtest.Import{Location: swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))}); err != nil {
		t.Fatal(err)
	}

	if _, err := selected.Register(ctx, id.ID, apiv1.CreatePathRequest{Path: "a/"}); err != nil {
		t.Fatal(err)
	}
	listed, err := selected.Path(ctx, id.ID, "a/")
	if err != nil || listed.Observation == nil || listed.Observation.Subtree == nil || listed.Observation.Subtree.FileCount != 4 || listed.Observation.Subtree.SizeBytes == nil || *listed.Observation.Subtree.SizeBytes != 115 {
		t.Fatalf("a path in the inventory after registration = (%+v, %v), want 4 objects and 115 bytes", listed, err)
	}

	if _, err := selected.Register(ctx, id.ID, apiv1.CreatePathRequest{Path: "created-after-the-listing/"}); err != nil {
		t.Fatal(err)
	}
	newer, err := selected.Path(ctx, id.ID, "created-after-the-listing/")
	if err != nil || newer.Observation != nil {
		t.Fatalf("a path newer than the inventory after registration = (%+v, %v), want it unobserved", newer, err)
	}
}
