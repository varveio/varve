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
