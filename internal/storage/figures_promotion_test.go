// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// pausedListing answers a build's read with figures, running during, where
// not nil, after the build took its snapshot and before it publishes.
type pausedListing struct {
	storage.FiguresCounter
	figures usage.Figures
	during  func()
}

func (listing *pausedListing) ReadFigures(context.Context, extid.StorageID, storage.FiguresSource, usage.FiguresRequest) (usage.Figures, error) {
	if listing.during != nil {
		listing.during()
	}
	return listing.figures, nil
}

func (*pausedListing) ReadFiguresWindows(context.Context, extid.StorageID, storage.FiguresSource, map[string]observation.Kind, *time.Time, *time.Time) (map[string]storage.ObservationWindow, error) {
	return nil, nil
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
	service := testServiceWith(t, storage.Machine{}, storage.Readers{Figures: listing})
	store := storeOf(t, service)
	id := addTestBucket(t, service, s3Bucket("archive", "us-east-1"))
	listed := time.Date(2026, 8, 13, 11, 0, 0, 0, time.UTC)
	imported, files := importedListing(id, extid.Payload{0xa1}, listed), int64(1)
	imported.Result.FileCount = &files
	putInUse(t, store, imported)

	options := storage.FiguresOptions{RegisterMinObjects: 1}
	if build, err := service.AnalyzeInventory(t.Context(), id, options); err != nil || build.AutomaticPaths != 1 {
		t.Fatalf("first build = (%+v, %v), want a/ registered automatically", build, err)
	}

	listing.during = func() {
		if _, err := store.ApplyRegistrationsAtomically(t.Context(), id, []storage.RegistrationWrite{{Path: "a/"}}, listed); err != nil {
			t.Error(err)
		}
	}
	build, err := service.AnalyzeInventory(t.Context(), id, options)
	if err != nil {
		t.Fatal(err)
	}
	if build.AutomaticPaths != 0 || build.Automatic == nil || build.Automatic.Kept != 0 || len(build.Automatic.Registered) != 0 || len(build.Automatic.Removed) != 0 {
		t.Fatalf("build left %d automatic registrations, %+v; want none", build.AutomaticPaths, build.Automatic)
	}
}
