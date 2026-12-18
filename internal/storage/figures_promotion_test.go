// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// pausedListing answers a build's read with figures, running during, where
// not nil, after the build took its snapshot and before it publishes.
type pausedListing struct {
	storage.BucketChildrenSource
	figures usage.Figures
	during  func()
}

func (listing *pausedListing) ReadFigures(context.Context, extid.StorageID, storage.FiguresSource, usage.FiguresRequest) (usage.Figures, error) {
	if listing.during != nil {
		listing.during()
	}
	return listing.figures, nil
}

// A person who registers an automatic registration while a build reads
// makes it manual, which the publication accepts: the build's answer
// counts it as no automatic registration it kept.
func TestAnalyzeInventoryCountsARegistrationMadeManualDuringTheRead(t *testing.T) {
	listing := &pausedListing{figures: usage.Figures{
		Objects: 1,
		Folders: map[string]int64{"a/": 1},
		Paths: map[string]usage.PathFigures{
			"":   {Profile: usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 1}}}},
			"a/": {Own: usage.OwnFigures{Measure: usage.Measure{Objects: 1}}, Profile: usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 1}}}},
		},
	}}
	service := testServiceWith(t, storage.Machine{}, storage.Readers{Buckets: listing})
	store := storeOf(t, service)
	id := addTestBucket(t, service, s3Bucket("archive", "us-east-1"))
	listed := time.Date(2026, 8, 13, 11, 0, 0, 0, time.UTC)
	inventory, manifest, files := extid.Payload{0xa1}, strings.Repeat("ab", 32), int64(1)
	if _, _, err := store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
		ID: inventory, StorageID: id, Location: "/listings/a", ImportedAt: listed,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: &files, ListingStartedAt: &listed, ListingFinishedAt: listed, ManifestSHA256: manifest},
	}); err != nil {
		t.Fatal(err)
	}
	use := storage.InventoryUse{
		StorageID: id, InventoryID: inventory,
		Handle: storage.InventoryHandleRecord{Location: "/listings/a", PublishedAt: listed, ManifestSHA256: manifest},
		Read:   storage.PathRead{StorageID: id, Source: storage.ObservationSourceInventory, InventoryID: &inventory, Run: manifest, BeganAt: listed, EndedAt: listed, Captured: map[string]bool{}},
	}
	if result, err := store.PutInventoryInUse(t.Context(), use, listed); err != nil || result.Refusal != nil {
		t.Fatalf("put in use = (%+v, %v)", result, err)
	}

	options := storage.FiguresOptions{RegisterMinObjects: 1}
	if build, err := service.AnalyzeInventory(t.Context(), id, options); err != nil || build.AutomaticPaths != 1 {
		t.Fatalf("first build = (%+v, %v), want a/ registered automatically", build, err)
	}

	listing.during = func() {
		if _, err := store.RegisterPath(t.Context(), id, "a/", nil, listed); err != nil {
			t.Error(err)
		}
	}
	build, err := service.AnalyzeInventory(t.Context(), id, options)
	if err != nil {
		t.Fatal(err)
	}
	if build.AutomaticPaths != 0 || build.Automatic == nil || build.Automatic.Kept != 0 || build.Automatic.Registered != 0 || build.Automatic.Removed != 0 {
		t.Fatalf("build left %d automatic registrations, %+v; want none", build.AutomaticPaths, build.Automatic)
	}
}
