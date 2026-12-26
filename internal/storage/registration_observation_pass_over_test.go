// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// churningStorage is a storage whose inventory in use is replaced under
// the first observation of a path, as imports landing one after another
// do: replace puts the next listing in use, at each read of the listing
// in use or, with onLive, at each live read instead. No listing has
// anything at the path. A live read takes a second of clock and finds
// one file of 42 bytes at each path it is asked for.
type churningStorage struct {
	storage.RefreshResolver
	kind    observation.Kind
	onLive  bool
	replace func()
	clock   *time.Time

	inventoryReads int
	limits         []observation.Limits
	paths          [][]string
}

func (source *churningStorage) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	return source, nil
}

func (source *churningStorage) ResolveInventory(context.Context, extid.StorageID, storage.RefreshBinding, storage.InventoryHandleRecord) (observation.MultiSource, error) {
	return churningListing{source: source}, nil
}

func (source *churningStorage) ObserveMany(_ context.Context, _ observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	source.limits = append(source.limits, limits)
	source.paths = append(source.paths, slices.Clone(paths))
	*source.clock = source.clock.Add(time.Second)
	if source.onLive {
		source.replace()
	}

	results := make([]observation.TargetResult, len(paths))
	for index, path := range paths {
		results[index] = directoryObservation(path, *source.clock)
		results[index].Result.Kind = source.kind
		results[index].Result.Stats = &observation.Stats{Count: 1, Bytes: 42, SizeBytes: new(int64(42))}
	}
	return results, nil
}

// churningListing is a read of churningStorage's listing in use, which
// has nothing at any path.
type churningListing struct {
	source *churningStorage
}

func (listing churningListing) ObserveMany(_ context.Context, _ observation.Target, paths []string, _ observation.Limits) ([]observation.TargetResult, error) {
	listing.source.inventoryReads++
	if !listing.source.onLive {
		listing.source.replace()
	}
	results := make([]observation.TargetResult, len(paths))
	for index, path := range paths {
		results[index] = observation.TargetResult{Path: path}
	}
	return results, nil
}

// publicationHook is the record's store with a step, before, run ahead
// of each publication of a first observation.
type publicationHook struct {
	*storesqlite.Store
	before func()
}

func (store publicationHook) PublishRegistrationObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace bool) (bool, error) {
	store.before()
	return store.Store.PublishRegistrationObservation(ctx, id, path, claim, record, replace)
}

func (store publicationHook) PublishPassedOverObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace bool) (bool, error) {
	store.before()
	return store.Store.PublishPassedOverObservation(ctx, id, path, claim, record, replace)
}

// registeredOn is a record with one storage and path registered on it,
// and the kind a live read finds at that path.
type registeredOn struct {
	store *storesqlite.Store
	id    extid.StorageID
	now   time.Time
	path  string
	kind  observation.Kind
}

func registeredOnBucket(liveListing bool) func(*testing.T) registeredOn {
	return func(t *testing.T) registeredOn {
		bucket := newRegistrationBucket(t, liveListing, nil, "runs/")
		return registeredOn{store: bucket.store, id: bucket.id, now: bucket.now, path: "runs/", kind: observation.KindPrefix}
	}
}

func registeredOnFilesystem(record storage.FilesystemRecord) func(*testing.T) registeredOn {
	return func(t *testing.T) registeredOn {
		fixture := newFilesystemInventoryFixture(t, record)
		if _, err := fixture.store.ApplyRegistrationsAtomically(context.Background(), fixture.id, []storage.RegistrationWrite{{Path: "dir"}}, fixture.now); err != nil {
			t.Fatal(err)
		}
		return registeredOn{store: fixture.store, id: fixture.id, now: fixture.now, path: "dir", kind: observation.KindDirectory}
	}
}

// firstFigures is what a test compares of an observation.
type firstFigures struct {
	Kind      observation.Kind
	Coverage  observation.Coverage
	Source    storage.ObservationSource
	Inventory bool
	Count     int64
	Size      int64
}

func figuresOf(record *storage.ObservationRecord) *firstFigures {
	if record == nil {
		return nil
	}
	figures := firstFigures{Kind: record.Kind, Coverage: record.Coverage, Source: record.Source, Inventory: record.InventoryID != nil}
	if record.Stats != nil {
		figures.Count = record.Stats.Count
		if record.Stats.SizeBytes != nil {
			figures.Size = *record.Stats.SizeBytes
		}
	}
	return &figures
}

// TestRegistrationPassesOverAnInventoryThatKeepsChanging replaces the
// inventory in use under every attempt of a path's first observation,
// more often than it chooses its source again, where no listing has
// anything at the path. Each listing is passed over, and the live read
// is the next source (Storage.live_listing, The first observation of a
// path being registered): succeeded from live where a live read is
// allowed, within the registration's one five-second deadline and for
// the path alone, even when the inventory is replaced once more just
// before that read is published, and skipped, with nothing read live,
// where it is not.
func TestRegistrationPassesOverAnInventoryThatKeepsChanging(t *testing.T) {
	liveBucket := &firstFigures{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Source: storage.ObservationSourceLive, Count: 1, Size: 42}
	liveFilesystem := &firstFigures{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Source: storage.ObservationSourceLive, Count: 1, Size: 42}
	for _, test := range []struct {
		name           string
		storage        func(*testing.T) registeredOn
		live           bool
		onLive         bool
		beforePublish  bool
		want           *firstFigures
		inventoryReads int
		limits         []observation.Limits
	}{
		{
			name:           "a Bucket with live listing on",
			storage:        registeredOnBucket(true),
			live:           true,
			want:           liveBucket,
			inventoryReads: 3,
			limits:         []observation.Limits{{MaxDuration: 5 * time.Second}},
		},
		{
			name:           "a Filesystem of this machine with live listing on",
			storage:        registeredOnFilesystem(storage.FilesystemRecord{LiveListing: true}),
			live:           true,
			want:           liveFilesystem,
			inventoryReads: 3,
			limits:         []observation.Limits{{MaxDuration: 5 * time.Second}},
		},
		{
			name:           "a Bucket replaced under each live read",
			storage:        registeredOnBucket(true),
			live:           true,
			onLive:         true,
			want:           liveBucket,
			inventoryReads: 3,
			limits:         []observation.Limits{{MaxDuration: 5 * time.Second}, {MaxDuration: 4 * time.Second}, {MaxDuration: 3 * time.Second}, {MaxDuration: 2 * time.Second}},
		},
		{
			name:           "a Bucket replaced again just before the live read is published",
			storage:        registeredOnBucket(true),
			live:           true,
			beforePublish:  true,
			want:           liveBucket,
			inventoryReads: 3,
			limits:         []observation.Limits{{MaxDuration: 5 * time.Second}},
		},
		{
			name:           "a Bucket with live listing off",
			storage:        registeredOnBucket(false),
			live:           true,
			inventoryReads: 3,
		},
		{
			name:           "a Filesystem of another machine",
			storage:        registeredOnFilesystem(storage.FilesystemRecord{LiveListing: true, Machine: storage.MachineRef{Name: "laptop"}}),
			live:           true,
			inventoryReads: 3,
		},
		{
			name:           "a batch item",
			storage:        registeredOnBucket(true),
			inventoryReads: 3,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			on := test.storage(t)
			now := on.now
			listings := byte(1)
			putInUse(t, on.store, importedListing(on.id, extid.Payload{listings}, on.now.Add(-time.Hour)))
			source := &churningStorage{kind: on.kind, onLive: test.onLive, clock: &now}
			source.replace = func() {
				listings++
				putInUse(t, on.store, importedListing(on.id, extid.Payload{listings}, on.now.Add(-time.Hour+time.Duration(listings)*time.Minute)))
			}
			clock := func() time.Time { return now }
			store := publicationHook{Store: on.store, before: func() {
				if test.beforePublish {
					source.replace()
				}
			}}
			refresher := storage.NewRefresher(store, source, teststorage.New(on.store, storage.Machine{}, storage.Readers{}, clock, nil), clock)

			published, err := refresher.ObserveFirst(ctx, on.id, on.path, registrationKey(t, on.store, on.id, on.path), test.live)
			if err != nil {
				t.Fatalf("first observation = %v, want no error", err)
			}
			if got := figuresOf(published); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("first observation published %+v, want %+v", got, test.want)
			}
			stored, err := on.store.GetRegisteredPath(ctx, on.id.Owner(), on.path)
			if err != nil {
				t.Fatal(err)
			}
			if got := figuresOf(stored.Observation); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("path after its first observation = %+v, want %+v", got, test.want)
			}

			if source.inventoryReads != test.inventoryReads {
				t.Fatalf("listings read = %d, want %d", source.inventoryReads, test.inventoryReads)
			}
			if !reflect.DeepEqual(source.limits, test.limits) {
				t.Fatalf("live read limits = %+v, want %+v", source.limits, test.limits)
			}
			for _, paths := range source.paths {
				if !reflect.DeepEqual(paths, []string{on.path}) {
					t.Fatalf("paths read live = %q, want the registered path alone", source.paths)
				}
			}
		})
	}
}

// TestRegistrationPassOverWithReplace exercises Refresher.ObserveRegistration
// with Replace: true after churning inventories force passOver to a live read:
// when the refresh generation still matches (even if the inventory changes
// again right before publication), the passed-over live observation replaces
// the earlier one and advances the generation; when a concurrent refresh or an
// inventory put in use moves the generation before publication, the passed-over
// read publishes nothing and preserves the newer observation.
func TestRegistrationPassOverWithReplace(t *testing.T) {
	liveBucket := &firstFigures{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Source: storage.ObservationSourceLive, Count: 1, Size: 42}
	concurrentRefresh := &firstFigures{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Source: storage.ObservationSourceLive, Count: 2, Size: 900}
	concurrentInventory := &firstFigures{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Source: storage.ObservationSourceInventory, Inventory: true, Count: 3, Size: 777}

	for _, test := range []struct {
		name           string
		beforePublish  func(t *testing.T, on registeredOn, listings *byte)
		wantPublished  *firstFigures
		wantStored     *firstFigures
		wantGenAdvance int64
	}{
		{
			name: "generation matches and replaces even if inventory changes again before publication",
			beforePublish: func(t *testing.T, on registeredOn, listings *byte) {
				*listings++
				putInUse(t, on.store, importedListing(on.id, extid.Payload{*listings}, on.now.Add(-time.Hour+time.Duration(*listings)*time.Minute)))
			},
			wantPublished:  liveBucket,
			wantStored:     liveBucket,
			wantGenAdvance: 1,
		},
		{
			name: "generation moved by a concurrent refresh before pass-over publication",
			beforePublish: func(t *testing.T, on registeredOn, _ *byte) {
				// ObservedAt is earlier than the passed-over live read (on.now+1s),
				// so only the refresh-generation guard keeps the concurrent refresh.
				read := storage.PathRead{
					StorageID: on.id,
					Path:      on.path,
					Source:    storage.ObservationSourceLive,
					BeganAt:   on.now,
					EndedAt:   on.now,
					LeftOut:   true,
					Found: map[string]storage.ObservationRecord{
						on.path: {Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 2, SizeBytes: new(int64(900))}},
					},
				}
				if _, err := on.store.PublishPathRefresh(context.Background(), on.id, read); err != nil {
					t.Fatal(err)
				}
			},
			wantPublished:  nil,
			wantStored:     concurrentRefresh,
			wantGenAdvance: 1,
		},
		{
			name: "generation moved by an inventory put in use observing the path before pass-over publication",
			beforePublish: func(t *testing.T, on registeredOn, listings *byte) {
				*listings++
				invID := extid.Payload{*listings}
				row := importedListing(on.id, invID, on.now)
				if _, _, err := on.store.InsertExternalInventory(context.Background(), row); err != nil {
					t.Fatal(err)
				}
				listed, manifest := row.Result.ListingFinishedAt, row.Result.ManifestSHA256
				use := storage.InventoryUse{
					StorageID:   on.id,
					InventoryID: invID,
					Handle:      storage.InventoryHandleRecord{Location: row.Location, PublishedAt: listed, ManifestSHA256: manifest},
					Read: storage.PathRead{
						StorageID:   on.id,
						Source:      storage.ObservationSourceInventory,
						InventoryID: &invID,
						Run:         manifest,
						BeganAt:     listed,
						EndedAt:     listed,
						Captured:    map[string]bool{on.path: true},
						Found: map[string]storage.ObservationRecord{
							on.path: {Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 3, SizeBytes: new(int64(777))}},
						},
					},
				}
				if result, err := on.store.PutInventoryInUse(context.Background(), use, listed); err != nil || result.Refusal != nil {
					t.Fatalf("put inventory in use = (%+v, %v)", result, err)
				}
			},
			wantPublished:  nil,
			wantStored:     concurrentInventory,
			wantGenAdvance: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			on := registeredOnBucket(true)(t)

			// Seed an earlier observation on the registered path so Replace: true is required.
			earlierAt := on.now.Add(-5 * time.Minute)
			earlier := storage.PathRead{
				StorageID: on.id,
				Path:      on.path,
				Source:    storage.ObservationSourceLive,
				BeganAt:   earlierAt,
				EndedAt:   earlierAt,
				LeftOut:   true,
				Found: map[string]storage.ObservationRecord{
					on.path: {Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, SizeBytes: new(int64(100))}},
				},
			}
			if _, err := on.store.PublishPathRefresh(ctx, on.id, earlier); err != nil {
				t.Fatal(err)
			}
			beforeClaim, err := on.store.ClaimRegistrationObservation(ctx, on.id, on.path, 0, true)
			if err != nil {
				t.Fatal(err)
			}

			now := on.now
			listings := byte(1)
			putInUse(t, on.store, importedListing(on.id, extid.Payload{listings}, on.now.Add(-time.Hour)))
			source := &churningStorage{kind: on.kind, clock: &now}
			source.replace = func() {
				listings++
				putInUse(t, on.store, importedListing(on.id, extid.Payload{listings}, on.now.Add(-time.Hour+time.Duration(listings)*time.Minute)))
			}
			clock := func() time.Time { return now }
			store := publicationHook{Store: on.store, before: func() {
				test.beforePublish(t, on, &listings)
			}}
			refresher := storage.NewRefresher(store, source, teststorage.New(on.store, storage.Machine{}, storage.Readers{}, clock, nil), clock)

			published, err := refresher.ObserveRegistration(ctx, on.id, on.path, beforeClaim.RegistrationKey, storage.RegistrationRead{Live: true, Replace: true})
			if err != nil {
				t.Fatalf("ObserveRegistration = %v, want no error", err)
			}
			if got := figuresOf(published); !reflect.DeepEqual(got, test.wantPublished) {
				t.Fatalf("published = %+v, want %+v", got, test.wantPublished)
			}
			stored, err := on.store.GetRegisteredPath(ctx, on.id.Owner(), on.path)
			if err != nil {
				t.Fatal(err)
			}
			if got := figuresOf(stored.Observation); !reflect.DeepEqual(got, test.wantStored) {
				t.Fatalf("stored observation = %+v, want %+v", got, test.wantStored)
			}
			afterClaim, err := on.store.ClaimRegistrationObservation(ctx, on.id, on.path, beforeClaim.RegistrationKey, true)
			if err != nil {
				t.Fatal(err)
			}
			if got := afterClaim.Generation - beforeClaim.Generation; got != test.wantGenAdvance {
				t.Errorf("generation advance = %d, want %d", got, test.wantGenAdvance)
			}
			if source.inventoryReads != 3 {
				t.Errorf("listings read = %d, want 3", source.inventoryReads)
			}
			if want := []observation.Limits{{MaxDuration: 5 * time.Second}}; !reflect.DeepEqual(source.limits, want) {
				t.Errorf("live read limits = %+v, want %+v", source.limits, want)
			}
		})
	}
}
