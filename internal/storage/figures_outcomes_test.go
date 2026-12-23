// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
)

// observed is the observation each of paths has, nil for none.
func (record lakeRecord) observed(t *testing.T, paths ...string) map[string]*storage.ObservationRecord {
	t.Helper()
	observed := map[string]*storage.ObservationRecord{}
	for _, path := range paths {
		row, err := record.store.GetRegisteredPath(t.Context(), record.id.Owner(), path)
		if err != nil {
			t.Fatalf("%q = %v", path, err)
		}
		observed[path] = row.Observation
	}
	return observed
}

// An inventory analysis stores the totals of a path whose own object has no
// length and leaves the path's observation as it is, none or an older one:
// the other paths, that object's folder among them, are observed from the
// listing.
func TestAnalyzeInventoryKeepsTheObservationOfAnObjectOfNoLength(t *testing.T) {
	const path = "a/d/e/f"
	for _, seen := range []bool{false, true} {
		name := "never observed"
		if seen {
			name = "observed before"
		}
		t.Run(name, func(t *testing.T) {
			record := newLakeRecord(t, focusLake())
			record.register(t, "a/d/")
			record.register(t, path)
			if seen {
				at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
				object := storage.ObservationRecord{Kind: observation.KindObject, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{Bytes: 5, SizeBytes: new(int64(5))}}
				read := storage.PathRead{StorageID: record.id, Path: path, Source: storage.ObservationSourceLive, BeganAt: at, EndedAt: at, Captured: map[string]bool{path: true}, Found: map[string]storage.ObservationRecord{path: object}}
				if _, err := record.store.PublishPathRefresh(t.Context(), record.id, read); err != nil {
					t.Fatal(err)
				}
			}
			before := record.observed(t, path)[path]
			if (before != nil) != seen {
				t.Fatalf("observation before the count = %+v, want one %t", before, seen)
			}

			record.count(t)
			after := record.observed(t, "", "a/d/", path)
			if !reflect.DeepEqual(after[path], before) {
				t.Errorf("observation of %s = %+v, want as before, %+v", path, after[path], before)
			}
			for folder, files := range map[string]int64{"": 15, "a/d/": 1} {
				if got := after[folder]; got == nil || got.Source != storage.ObservationSourceInventory || got.Stats == nil || got.Stats.Count != files {
					t.Errorf("observation of %q = %+v, want %d objects of the listing", folder, got, files)
				}
			}
			own := record.figures(t).own[path]
			if own.Measure != (usage.Measure{Objects: 1, Unsized: 1}) {
				t.Errorf("own totals of %s = %+v, want one object of no length", path, own.Measure)
			}
			if !record.figures(t).complete {
				t.Error("the figures are not complete")
			}
		})
	}
}

// A change of the Bucket's region while an inventory analysis reads does
// not refuse its publication: the figures are stored complete, with the
// class minimums of the region the analysis began with, until the next
// analysis stores them with those of the region now, which has none.
//
// "Complete" is the record's own stamp on the figures, not what a report
// shows: usage.FromStored refuses, with an UnansweredError, figures that
// hold a class counted at a minimum other than its request's.
func TestAnalyzeInventoryStoresTheClassMinimumsItBeganWith(t *testing.T) {
	record := newLakeRecord(t, focusLake())
	// us-nowhere-1 is in no price list, so its classes have no minimum.
	region := "us-nowhere-1"
	record.lake.counted = func() {
		record.lake.counted = nil
		if _, err := record.service.UpdateStorage(t.Context(), storage.StorageRef{ID: &record.id}, storage.StorageUpdate{S3: &storage.S3Update{Region: &region}}); err != nil {
			t.Error(err)
		}
	}
	minimums := func() map[string]int64 {
		t.Helper()
		figures := record.figures(t)
		if !figures.complete {
			t.Error("the figures are not complete")
		}
		minimums := map[string]int64{}
		for _, class := range figures.own[""].Classes {
			minimums[class.Label] = class.Minimum
		}
		return minimums
	}

	record.count(t)
	resource, err := record.store.GetResource(t.Context(), record.id)
	if err != nil || resource.Bucket.Region == nil || *resource.Bucket.Region != region {
		t.Fatalf("Bucket = (%+v, %v), want it moved to %s during the count", resource.Bucket, err, region)
	}
	if got, want := minimums(), map[string]int64{"": 0, "STANDARD": 0, "STANDARD_IA": 131072, "GLACIER_IR": 131072}; !reflect.DeepEqual(got, want) {
		t.Errorf("class minimums after a count during which the region changed = %v, want %v", got, want)
	}

	record.count(t)
	if got, want := minimums(), map[string]int64{"": 0, "STANDARD": 0, "STANDARD_IA": 0, "GLACIER_IR": 0}; !reflect.DeepEqual(got, want) {
		t.Errorf("class minimums after the next count = %v, want %v", got, want)
	}
}

// lostReceipts is a record that writes a batch of registrations and then
// fails to read their receipts, as a busy record does.
type lostReceipts struct {
	*storesqlite.Store
}

func (record lostReceipts) ApplyRegistrations(ctx context.Context, id extid.StorageID, writes []storage.RegistrationWrite, now time.Time) ([]storage.RegistrationWriteResult, error) {
	if _, err := record.Store.ApplyRegistrations(ctx, id, writes, now); err != nil {
		return nil, err
	}
	return nil, apierr.Wrap(apierr.CodeUnavailable, "the record is busy", nil, apierr.RecordFailure(errors.New("database is locked")))
}

// A batch whose receipts the record fails to read once it is written fails
// as a whole and keeps its registrations: k has the figures read for it
// before the batch, while a/x.dat and top.bin, whose figures are read once
// a batch is written, have none, under figures still complete. The next
// analysis counts them.
func TestABatchWhoseReceiptsFailKeepsItsPathsAndReadsNoMoreFigures(t *testing.T) {
	lake := focusLake()
	record := newLakeRecord(t, lake)
	now := func() time.Time { return time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC) }
	record.service = teststorage.New(lostReceipts{Store: record.store}, storage.Machine{}, storage.Readers{Figures: lake}, now, strings.NewReader(strings.Repeat("r", 256)))
	record.count(t)
	lake.keysRead()

	outcomes, err := record.service.ApplyPathBatch(t.Context(), record.id, storage.PathBatch{Items: []storage.PathBatchItem{{Path: "k"}, {Path: "a/x.dat"}, {Path: "top.bin"}}})
	if outcomes != nil {
		t.Errorf("the batch answered %+v, want no outcomes", outcomes)
	}
	assertCode(t, err, apierr.CodeUnavailable)
	if read := lake.keysRead(); !slices.Equal(read, []string{"k"}) {
		t.Errorf("the batch read %q, want k alone", read)
	}
	paths := []string{"", "a/x.dat", "k", "top.bin"}
	got := record.figures(t)
	if !got.complete || !slices.Equal(got.paths, paths) || !slices.Equal(got.counted(), []string{"", "k"}) {
		t.Errorf("complete %t, registered %q, with own totals %q; want complete, %q, the root and k", got.complete, got.paths, got.counted(), paths)
	}
	wantOwn(t, "the batch", lake.objects, got)

	record.count(t)
	if counted := record.figures(t).counted(); !slices.Equal(counted, paths) {
		t.Errorf("paths with own totals after a count = %q, want %q", counted, paths)
	}
}
