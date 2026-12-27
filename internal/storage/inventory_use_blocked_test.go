// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestInventoryUseKeepsAPathItsReaderCannotReach puts in use a full
// inventory of a Filesystem with two paths registered before the listing
// began: one below a mount, where its reader found nothing and cannot say
// that nothing is there (TargetResult.Blocked), and a genuinely absent
// control path that the reader reports missing. The blocked path keeps its
// earlier observation as not_reached, while the genuinely absent control path
// is marked absent by the inventory, whether both were registered before the
// preparation read the listing or since. Their registered_at is before the
// listing began, as when the clock that stamped it is behind the listing's,
// so that nothing but the reader's word keeps the blocked path from being
// absent.
func TestInventoryUseKeepsAPathItsReaderCannotReach(t *testing.T) {
	const (
		below = "mnt/below"
		gone  = "gone"
	)
	tests := []struct {
		name  string
		since bool
	}{
		{name: "registered before the preparation"},
		{name: "registered since the preparation", since: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{})
			listed := fixture.now.Add(-time.Hour)
			observed := listed.Add(-30 * time.Minute)
			row := storage.ExternalInventory{
				ID:         extid.Payload{1},
				StorageID:  fixture.id,
				Location:   "/listings/mount",
				ImportedAt: listed,
				Result:     truncatedResult(listed),
			}
			row.Result.Coverage = storage.InventoryCoverageFull
			if _, _, err := fixture.store.InsertExternalInventory(ctx, row); err != nil {
				t.Fatal(err)
			}
			record, err := fixture.store.GetInventoryRecord(ctx, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			// register registers both paths and gives each an observation from
			// before the listing.
			register := func() {
				t.Helper()
				if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: below}, {Path: gone}}, listed.Add(-time.Hour)); err != nil {
					t.Fatal(err)
				}
				for _, path := range []string{below, gone} {
					earlier := storage.PathRead{
						StorageID: fixture.id,
						Path:      path,
						Source:    storage.ObservationSourceLive,
						BeganAt:   observed,
						EndedAt:   observed,
						Captured:  map[string]bool{path: true},
						Found: map[string]storage.ObservationRecord{path: {
							Kind:     reconcile.KindFile,
							Coverage: reconcile.CoverageFull,
							Exact:    &storage.ExactRecord{SizeBytes: new(int64(7))},
						}},
					}
					if result, err := fixture.store.PublishPathRefresh(ctx, fixture.id, earlier); err != nil || result.UpdatedCount != 1 {
						t.Fatalf("publish earlier observation for %q = (%+v, %v)", path, result, err)
					}
				}
			}

			if !test.since {
				register()
			}
			use, err := fixture.refresher(fullInventoryBlockedAndAbsent(listed, below, gone)).PrepareInventoryUse(ctx, storage.UsableInventory{Record: record}, row.Location)
			if err != nil {
				t.Fatal(err)
			}
			if test.since {
				register()
			}
			result, err := fixture.store.PutInventoryInUse(ctx, use, fixture.now)
			if err != nil || !result.Changed || result.Refusal != nil {
				t.Fatalf("put inventory in use = (%+v, %v)", result, err)
			}

			wantKept := &storage.ObservationRecord{
				Kind:             reconcile.KindFile,
				Coverage:         reconcile.CoverageFull,
				Exact:            &storage.ExactRecord{Bytes: 7, SizeBytes: new(int64(7))},
				ObservedFrom:     &observed,
				ObservedAt:       observed,
				CurrentThroughAt: storage.ComputeCurrentThrough(observed, false),
				Source:           storage.ObservationSourceLive,
			}
			afterBelow, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), below)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(afterBelow.Observation, wantKept) {
				t.Errorf("path below the mount is observed %+v, want %+v kept", afterBelow.Observation, wantKept)
			}

			wantAbsent := &storage.ObservationRecord{
				Kind:             reconcile.KindAbsent,
				Coverage:         reconcile.CoverageFull,
				ObservedFrom:     row.Result.ListingStartedAt,
				ObservedAt:       listed,
				CurrentThroughAt: storage.ComputeCurrentThrough(listed, false),
				Source:           storage.ObservationSourceInventory,
				Run:              row.Result.ManifestSHA256,
				InventoryID:      &row.ID,
			}
			afterGone, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), gone)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(afterGone.Observation, wantAbsent) {
				t.Errorf("genuinely absent control path is observed %+v, want %+v", afterGone.Observation, wantAbsent)
			}

			// The root and the genuinely absent control path are the two paths updated.
			if result.Refresh.UpdatedCount != 2 || result.Refresh.UnchangedCount != 1 {
				t.Errorf("%d updated and %d unchanged, want 2 and 1", result.Refresh.UpdatedCount, result.Refresh.UnchangedCount)
			}
			if want := []storage.UnchangedPath{{Path: below, Reason: storage.UnchangedNotReached}}; !slices.Equal(result.Refresh.Unchanged, want) {
				t.Errorf("unchanged = %+v, want %+v", result.Refresh.Unchanged, want)
			}
		})
	}
}

// fullInventoryBlockedAndAbsent is fullInventory, except blocked cannot be
// reached by the reader and absent is genuinely missing from the listing.
func fullInventoryBlockedAndAbsent(listed time.Time, blocked, absent string) inventoryStubResolver {
	full := fullInventory(listed)
	return inventoryStubResolver{observe: func(paths []string) []reconcile.TargetResult {
		results := full.observe(paths)
		for index, path := range paths {
			switch path {
			case blocked:
				results[index] = reconcile.TargetResult{Path: path, Blocked: true}
			case absent:
				results[index] = reconcile.TargetResult{Path: path}
			}
		}
		return results
	}}
}
