// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

func TestRepeatRegistrationKeepsNewerLiveObservation(t *testing.T) {
	ctx := t.Context()
	selected := openV1Record(t)
	bucket := selected.gcsTestBucket(t, true)
	id := swathtest.StorageIDOf(t, bucket)
	if err := selected.ImportInUse(ctx, bucket.ID, swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))); err != nil {
		t.Fatal(err)
	}

	const path = "a/"
	first, err := selected.Register(ctx, bucket.ID, apiv1.CreatePathRequest{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	assertRefreshed(t, path, first.Refresh, apiv1.SourceInventory)
	inventory := observationOf(t, selected, id, path)
	if inventory == nil || inventory.Source != storage.ObservationSourceInventory {
		t.Fatalf("initial observation = %+v, want inventory", inventory)
	}

	// Publish a later live reading, which advances the refresh generation
	// while the older inventory is still in use.
	later := inventory.ObservedAt.Add(time.Hour)
	live := storage.PathRead{
		StorageID: id,
		Path:      path,
		Source:    storage.ObservationSourceLive,
		BeganAt:   later,
		EndedAt:   later,
		Captured:  map[string]bool{path: true},
		Found: map[string]storage.ObservationRecord{
			path: {Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, SizeBytes: new(int64(100))}},
		},
	}
	published, err := selected.store.PublishPathRefresh(ctx, id, live)
	if err != nil || published.UpdatedCount != 1 {
		t.Fatalf("live publication = (%+v, %v), want one update", published, err)
	}
	before := observationOf(t, selected, id, path)
	if before == nil || before.Source != storage.ObservationSourceLive || !before.ObservedAt.Equal(later) {
		t.Fatalf("observation before repeat = %+v, want the newer live reading", before)
	}

	repeat, err := selected.Register(ctx, bucket.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	if repeat.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped {
		t.Errorf("repeat registration refresh outcome = %q, want %q", repeat.Refresh.Outcome, apiv1.RegistrationRefreshOutcomeSkipped)
	}
	got, want := swathtest.AsJSON(t, observationOf(t, selected, id, path)), swathtest.AsJSON(t, before)
	if got != want {
		t.Errorf("observation after repeat = %s, want unchanged %s", got, want)
	}
}
