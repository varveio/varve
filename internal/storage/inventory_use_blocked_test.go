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
// inventory of a Filesystem with a path registered below a mount in it,
// where its reader found nothing and cannot say that nothing is there
// (TargetResult.Blocked). The path keeps the observation it has, as
// not_reached, whether it was registered before the preparation read the
// listing or since. Its registered_at is before the listing began, as when
// the clock that stamped it is behind the listing's, so that nothing but
// the reader's word keeps it from being absent.
func TestInventoryUseKeepsAPathItsReaderCannotReach(t *testing.T) {
	const below = "mnt/below"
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
			// register registers the path and gives it an observation from
			// before the listing.
			register := func() {
				t.Helper()
				if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: below}}, listed.Add(-time.Hour)); err != nil {
					t.Fatal(err)
				}
				observed := listed.Add(-30 * time.Minute)
				earlier := storage.PathRead{
					StorageID: fixture.id,
					Path:      below,
					Source:    storage.ObservationSourceLive,
					BeganAt:   observed,
					EndedAt:   observed,
					Captured:  map[string]bool{below: true},
					Found: map[string]storage.ObservationRecord{below: {
						Kind:     reconcile.KindFile,
						Coverage: reconcile.CoverageFull,
						Exact:    &storage.ExactRecord{SizeBytes: new(int64(7))},
					}},
				}
				if result, err := fixture.store.PublishPathRefresh(ctx, fixture.id, earlier); err != nil || result.UpdatedCount != 1 {
					t.Fatalf("publish the earlier observation = (%+v, %v)", result, err)
				}
			}

			if !test.since {
				register()
			}
			use, err := fixture.refresher(fullInventoryBlockedAt(listed, below)).PrepareInventoryUse(ctx, storage.UsableInventory{Record: record}, row.Location)
			if err != nil {
				t.Fatal(err)
			}
			if test.since {
				register()
			}
			before, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), below)
			if err != nil || before.Observation == nil {
				t.Fatalf("path before the use = (%+v, %v), want its earlier observation", before.Observation, err)
			}
			result, err := fixture.store.PutInventoryInUse(ctx, use, fixture.now)
			if err != nil || !result.Changed || result.Refusal != nil {
				t.Fatalf("put inventory in use = (%+v, %v)", result, err)
			}

			after, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), below)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(after.Observation, before.Observation) {
				t.Errorf("path below the mount is observed %+v, want %+v kept", after.Observation, before.Observation)
			}
			// The root is the one path updated.
			if result.Refresh.UpdatedCount != 1 || result.Refresh.UnchangedCount != 1 {
				t.Errorf("%d updated and %d unchanged, want 1 and 1", result.Refresh.UpdatedCount, result.Refresh.UnchangedCount)
			}
			if want := []storage.UnchangedPath{{Path: below, Reason: storage.UnchangedNotReached}}; !slices.Equal(result.Refresh.Unchanged, want) {
				t.Errorf("unchanged = %+v, want %+v", result.Refresh.Unchanged, want)
			}
		})
	}
}

// fullInventoryBlockedAt is fullInventory, but for the path blocked, where
// the reader cannot say whether anything is there.
func fullInventoryBlockedAt(listed time.Time, blocked string) inventoryStubResolver {
	full := fullInventory(listed)
	return inventoryStubResolver{observe: func(paths []string) []reconcile.TargetResult {
		results := full.observe(paths)
		for index, path := range paths {
			if path == blocked {
				results[index] = reconcile.TargetResult{Path: path, Blocked: true}
			}
		}
		return results
	}}
}
