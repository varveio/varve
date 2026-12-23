// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

func TestBucketLiveListingOffReadsOnlyItsInventory(t *testing.T) {
	harness := newBrowseHarness(t)
	ctx := context.Background()
	providerCalls := 0
	harness.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		providerCalls++
		return liveObjectLister(), nil
	})

	created, err := harness.record.AddStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, LiveListing: new(false), Protocol: new(apiv1.StorageProtocolS3), Settings: swathtest.NewStorageSettings(apiv1.NewS3Bucket{Bucket: "fixture-bucket", Region: "us-east-1"})})
	if err != nil || created.Storage.LiveListing {
		t.Fatalf("create Bucket = (%+v, %v), want live listing off", created.Storage, err)
	}
	id := swathtest.StorageIDOf(t, created.Storage)

	_, err = contentsPage(harness, id, "", 10, nil)
	assertLiveListingOff(t, err)
	_, err = harness.inventories.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 10})
	assertLiveListingOff(t, err)
	if providerCalls != 0 {
		t.Fatalf("a Bucket with live listing off was listed live %d times", providerCalls)
	}

	harness.importSwath(t, id, swathtest.Dataset(t, swathtest.S3Objects))
	page, err := contentsPage(harness, id, "", 10, nil)
	if err != nil || page.Source != storage.EntrySourceInventory {
		t.Fatalf("inventory page = (%+v, %v)", page, err)
	}
	entries, err := harness.inventories.ListEntries(ctx, id, "", explore.EntriesRequest{Limit: 10})
	if err != nil || entries.Source != storage.EntrySourceInventory {
		t.Fatalf("inventory entries = (%+v, %v)", entries, err)
	}
	if providerCalls != 0 {
		t.Fatalf("a Bucket with an inventory was listed live %d times", providerCalls)
	}

	live := harness.bucket(t, "live-bucket")
	page, err = contentsPage(harness, live, "", 10, nil)
	if err != nil || page.Source != storage.EntrySourceLive || providerCalls != 1 {
		t.Fatalf("live page = (%+v, %v), provider calls %d", page, err, providerCalls)
	}
}

func TestFilesystemLiveListingIsOnUntilTurnedOff(t *testing.T) {
	harness := newBrowseHarness(t)
	ctx := context.Background()
	created, err := harness.record.AddStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindFilesystem, Settings: swathtest.NewStorageSettings(apiv1.NewFilesystem{Path: t.TempDir()})})
	if err != nil || !created.Storage.LiveListing {
		t.Fatalf("create Filesystem = (%+v, %v), want live listing on", created.Storage, err)
	}
	id := swathtest.StorageIDOf(t, created.Storage)

	live := storage.EntrySourceLive
	if _, err := harness.inventories.ListEntries(ctx, id, "", explore.EntriesRequest{Source: &live, Limit: 10}); err != nil {
		t.Fatalf("live entries = %v", err)
	}

	harness.setLiveListing(t, id, false)
	_, err = harness.inventories.ListEntries(ctx, id, "", explore.EntriesRequest{Source: &live, Limit: 10})
	assertLiveListingOff(t, err)
}

func assertLiveListingOff(t *testing.T, err error) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInventoryRequired || portable.Details()["reason"] != "live_listing_off" {
		t.Fatalf("error = %v, want INVENTORY_REQUIRED for reason live_listing_off", err)
	}
}
