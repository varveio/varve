// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// A case the contract leaves undecided, held as it is today so that a
// change of it shows: each of the three inventories a registration reads
// has something at the path, and each is replaced before its figures are
// published. The registration answers no observation and no error, which is
// a skipped outcome, reads nothing live, though it may, and leaves the path
// as it was, unobserved, or, with replace, with the observation it had. The
// next read publishes.
//
// api/v1/spec/api/schemas/Storage.md, "The first observation of a path
// being registered", does not say what follows when an inventory that has
// the path is replaced while it is read. Inventories that have nothing at
// the path are passed over for the live read
// (TestRegistrationPassesOverAnInventoryThatKeepsChanging).
func TestRegistrationPublishesNothingWhenEachInventoryWithThePathIsReplaced(t *testing.T) {
	for _, test := range []struct {
		name    string
		replace bool
	}{
		{name: "a first observation"},
		{name: "replacing an observation", replace: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{LiveListing: true})
			if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "dir"}}, fixture.now); err != nil {
				t.Fatal(err)
			}
			if test.replace {
				at := fixture.now.Add(-2 * time.Hour)
				seen := storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, SizeBytes: new(int64(100))}}
				read := storage.PathRead{StorageID: fixture.id, Path: "dir", Source: storage.ObservationSourceLive, BeganAt: at, EndedAt: at, LeftOut: true, Found: map[string]storage.ObservationRecord{"dir": seen}}
				if _, err := fixture.store.PublishPathRefresh(ctx, fixture.id, read); err != nil {
					t.Fatal(err)
				}
			}
			before, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "dir")
			if err != nil || (before.Observation != nil) != test.replace {
				t.Fatalf("dir = (%+v, %v), want it observed %t", before.Observation, err, test.replace)
			}

			inventories := 0
			replaceInventory := func() storage.InventoryHandleRecord {
				inventories++
				return putInUse(t, fixture.store, importedListing(fixture.id, extid.Payload{byte(inventories)}, fixture.now.Add(time.Duration(inventories-60)*time.Minute)))
			}
			// Every read is of the inventory put in use last, and puts
			// another in use before it answers.
			resolver := &swappingInventory{first: replaceInventory().Location}
			resolver.swap = func() { resolver.first = replaceInventory().Location }

			refresher, key := fixture.refresher(resolver), registrationKey(t, fixture.store, fixture.id, "dir")
			options := storage.RegistrationRead{Live: true, Replace: test.replace}
			record, err := refresher.ObserveRegistration(ctx, fixture.id, "dir", key, options)
			if record != nil || err != nil {
				t.Fatalf("ObserveRegistration = (%+v, %v), want neither an observation nor an error", record, err)
			}
			if inventories != 4 || resolver.live != 0 {
				t.Errorf("replaced the inventory %d times and read live %d times, want 3 and none", inventories-1, resolver.live)
			}
			after, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "dir")
			if err != nil || !reflect.DeepEqual(after, before) {
				t.Errorf("dir = (%+v, %v), want it as before, %+v", after, err, before)
			}

			resolver.first = ""
			record, err = refresher.ObserveRegistration(ctx, fixture.id, "dir", key, options)
			if err != nil || record == nil || record.InventoryID == nil || *record.InventoryID != (extid.Payload{4}) || record.Stats.Bytes != 900 {
				t.Errorf("the next read = (%+v, %v), want the figures of the inventory in use", record, err)
			}
		})
	}
}

// Putting a listing of a whole Bucket of more than ScanFileLimit files in
// use reads no path of it: the root and every registered path, one
// registered since the use was prepared too, keep the observation they
// have, of the inventory in use before, or none, and each is answered as
// not reached, while the stored totals are cleared. One of exactly
// ScanFileLimit files is read, and its observations replace them.
func TestPuttingAListingOverTheLimitInUseKeepsEveryObservation(t *testing.T) {
	for _, test := range []struct {
		name     string
		files    int64
		measured bool
	}{
		{"one file over the limit", storage.DefaultScanFileLimit + 1, false},
		{"at the limit", storage.DefaultScanFileLimit, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			record := newLakeRecord(t, focusLake())
			record.register(t, "a/")
			record.register(t, "k")
			record.count(t)
			record.register(t, "p/")

			listed := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
			row := importedListing(record.id, extid.Payload{8}, listed)
			row.Result.FileCount = &test.files
			if _, _, err := record.store.InsertExternalInventory(ctx, row); err != nil {
				t.Fatal(err)
			}
			inventory, err := record.store.UsableInventory(ctx, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			var read []string
			resolver := inventoryStubResolver{observe: func(paths []string) []observation.TargetResult {
				read = append(read, paths...)
				results := make([]observation.TargetResult, len(paths))
				for index, path := range paths {
					results[index] = directoryObservation(path, listed)
					results[index].Result.Kind = observation.KindPrefix
					results[index].Result.Stats = &observation.Stats{Count: 2, Bytes: 20, SizeBytes: new(int64(20))}
				}
				return results
			}}
			clock := func() time.Time { return listed }
			use, err := storage.NewRefresher(record.store, resolver, record.service, clock).PrepareInventoryUse(ctx, inventory, row.Location)
			if err != nil {
				t.Fatal(err)
			}
			record.register(t, "p/q/")

			paths := []string{"", "a/", "k", "p/", "p/q/"}
			rows := func() map[string]storage.PathRecord {
				t.Helper()
				rows := map[string]storage.PathRecord{}
				for _, path := range paths {
					row, err := record.store.GetRegisteredPath(ctx, record.id.Owner(), path)
					if err != nil {
						t.Fatal(err)
					}
					rows[path] = row
				}
				return rows
			}
			before := rows()
			for _, path := range paths {
				seen := before[path].Observation
				if counted := path != "p/" && path != "p/q/"; (seen != nil) != counted || counted && *seen.InventoryID != (extid.Payload{7}) {
					t.Fatalf("%q before = %+v, want it observed %t, from the first inventory", path, seen, counted)
				}
			}

			result, err := record.store.PutInventoryInUse(ctx, use, listed)
			if err != nil || !result.Changed || result.Refusal != nil || result.Previous == nil || *result.Previous != (extid.Payload{7}) {
				t.Fatalf("PutInventoryInUse = (%+v, %v), want it in use in place of the first", result, err)
			}
			if inUse, ok, err := record.store.InventoryInUse(ctx, record.id); err != nil || !ok || inUse.ID != row.ID || inUse.Handle == nil || inUse.Handle.ManifestSHA256 != row.Result.ManifestSHA256 {
				t.Errorf("in use = (%+v, %t, %v), want the listing", inUse, ok, err)
			}
			if figures := record.figures(t); figures.complete || len(figures.own)+len(figures.profiles) != 0 {
				t.Errorf("figures = %+v, want none", figures)
			}

			after := rows()
			if test.measured {
				if result.Refresh.UpdatedCount != 5 || result.Refresh.UnchangedCount != 0 || len(read) == 0 {
					t.Errorf("result = %+v, read %q; want every path read and written", result.Refresh, read)
				}
				for path, row := range after {
					if row.Observation == nil || *row.Observation.InventoryID != (extid.Payload{8}) || row.Observation.Stats.Count != 2 {
						t.Errorf("%q = %+v, want the listing's observation", path, row.Observation)
					}
				}
				return
			}
			var unchanged []storage.UnchangedPath
			for _, path := range paths {
				unchanged = append(unchanged, storage.UnchangedPath{Path: path, Reason: storage.UnchangedNotReached})
			}
			if result.Refresh.UpdatedCount != 0 || result.Refresh.UnchangedCount != 5 || !slices.Equal(result.Refresh.Unchanged, unchanged) || len(read) != 0 {
				t.Errorf("result = %+v, read %q; want every path not reached and nothing read", result.Refresh, read)
			}
			if !reflect.DeepEqual(after, before) {
				t.Errorf("rows = %+v, want as before, %+v", after, before)
			}
		})
	}
}
