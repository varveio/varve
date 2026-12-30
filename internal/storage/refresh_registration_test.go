// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// truncatingSource records each live read and reports every path it is
// asked for read in part, as a walk that its budget ended does.
type truncatingSource struct {
	storage.RefreshResolver
	limits []observation.Limits
	paths  [][]string
}

func (source *truncatingSource) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	return source, nil
}

func (*truncatingSource) ResolveInventory(context.Context, extid.StorageID, storage.RefreshBinding, storage.InventoryHandleRecord) (observation.MultiSource, error) {
	return nil, apierr.New(apierr.CodeCapabilityUnavailable, "inventory refresh is unavailable", nil)
}

func (source *truncatingSource) ObserveMany(_ context.Context, _ observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	source.limits = append(source.limits, limits)
	source.paths = append(source.paths, paths)
	results := make([]observation.TargetResult, len(paths))
	for index, path := range paths {
		results[index] = result(path, observation.CoverageTruncated)
		results[index].Result.Kind = observation.KindPrefix
	}
	return results, nil
}

// registrationBucket is a record with one S3 Bucket and paths registered
// on it, read through source.
type registrationBucket struct {
	store     *storesqlite.Store
	id        extid.StorageID
	now       time.Time
	service   *storage.Service
	refresher *storage.Refresher
}

func newRegistrationBucket(t *testing.T, liveListing bool, source storage.RefreshResolver, paths ...string) registrationBucket {
	t.Helper()
	ctx := context.Background()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))

	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	if _, _, err := store.AddBucket(ctx, storage.BucketAddition{
		Record: storage.BucketRecord{ID: id.Payload, Slug: "archive", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "archive", Options: map[string]string{"region": "us-east-1", "path_style": "false"}, LiveListing: liveListing, CreatedAt: now, UpdatedAt: now},
		Repeat: func(storage.Resource) error { return nil },
		Admit:  func() error { return nil },
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: path}}, now); err != nil {
			t.Fatal(err)
		}
	}

	clock := func() time.Time { return now }
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, clock, nil)
	refresher := storage.NewRefresher(store, source, service, clock)
	return registrationBucket{store: store, id: id, now: now, service: service, refresher: refresher}
}

// observeFully publishes a full observation of path, as a refresh of it
// does, and answers the path's refresh generation after it.
func (bucket registrationBucket) observeFully(t *testing.T, path string) int64 {
	t.Helper()
	ctx := context.Background()
	if _, err := bucket.store.PublishPathRefresh(ctx, bucket.id, bucket.fullRead(path)); err != nil {
		t.Fatal(err)
	}
	claim, err := bucket.store.ClaimRegistrationObservation(ctx, bucket.id, path, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	return claim.Generation
}

// fullRead is a live read of path that found a full observation there and
// speaks for nothing under it.
func (bucket registrationBucket) fullRead(path string) storage.PathRead {
	full := storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, SizeBytes: new(int64(100))}}
	return storage.PathRead{StorageID: bucket.id, Path: path, Source: storage.ObservationSourceLive, BeganAt: bucket.now, EndedAt: bucket.now, LeftOut: true, Found: map[string]storage.ObservationRecord{path: full}}
}

// TestRegistrationLiveReadIsBoundedAndPublishesTruncation gives a path
// registered on a Bucket with no inventory its figures by a live read
// bounded to five seconds, publishing the truncated result the budget
// leaves. It reads nothing for a batch item, nor once the Bucket's live
// listing is off.
func TestRegistrationLiveReadIsBoundedAndPublishesTruncation(t *testing.T) {
	ctx := context.Background()
	source := &truncatingSource{}
	bucket := newRegistrationBucket(t, true, source, "runs/", "later/")

	if _, err := bucket.refresher.ObserveFirst(ctx, bucket.id, "runs/", registrationKey(t, bucket.store, bucket.id, "runs/"), false); err != nil {
		t.Fatal(err)
	}
	if len(source.limits) != 0 {
		t.Fatalf("live reads for a batch item = %+v, want none", source.limits)
	}

	if _, err := bucket.refresher.ObserveFirst(ctx, bucket.id, "runs/", registrationKey(t, bucket.store, bucket.id, "runs/"), true); err != nil {
		t.Fatal(err)
	}
	if len(source.limits) != 1 || source.limits[0] != (observation.Limits{MaxDuration: 5 * time.Second}) {
		t.Fatalf("live reads = %+v, want one bounded to five seconds", source.limits)
	}
	runs, err := bucket.store.GetRegisteredPath(ctx, bucket.id.Owner(), "runs/")
	if err != nil || runs.Observation == nil || runs.Observation.Coverage != observation.CoverageTruncated {
		t.Fatalf("path after a budgeted read = (%+v, %v), want a truncated observation", runs.Observation, err)
	}

	if _, err := bucket.store.UpdateStorage(ctx, storage.StorageRef{ID: &bucket.id}, bucket.now, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		changed := *current.Bucket
		changed.LiveListing = false
		current.Bucket = &changed
		return current, nil
	}, storage.UpdateStorageOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := bucket.refresher.ObserveFirst(ctx, bucket.id, "later/", registrationKey(t, bucket.store, bucket.id, "later/"), true); err != nil {
		t.Fatal(err)
	}
	if len(source.limits) != 1 {
		t.Fatalf("live reads with live listing off = %d, want none", len(source.limits)-1)
	}
}

// attachingSource is a live read during which attach runs once, as a
// write that lands mid-read does.
type attachingSource struct {
	truncatingSource
	attach func(context.Context) error
}

func (source *attachingSource) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	return source, nil
}

func (source *attachingSource) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	if source.attach != nil {
		if err := source.attach(ctx); err != nil {
			return nil, err
		}
		source.attach = nil
	}
	return source.truncatingSource.ObserveMany(ctx, target, paths, limits)
}

// TestRegistrationLiveReadGivesWayToAnInventoryAttachedMidRead attaches an
// inventory while a registration reads a path live: the live figures are
// not published, and the source is chosen again against that inventory.
func TestRegistrationLiveReadGivesWayToAnInventoryAttachedMidRead(t *testing.T) {
	ctx := context.Background()
	source := &attachingSource{}
	bucket := newRegistrationBucket(t, true, source, "runs/")
	source.attach = func(context.Context) error {
		putInUse(t, bucket.store, importedListing(bucket.id, extid.Payload{0xee}, bucket.now.Add(-time.Hour)))
		return nil
	}

	if _, err := bucket.refresher.ObserveFirst(ctx, bucket.id, "runs/", registrationKey(t, bucket.store, bucket.id, "runs/"), true); err != nil {
		t.Fatal(err)
	}
	if len(source.paths) != 2 {
		t.Fatalf("live reads = %d, want the first given up and a second after the inventory was tried", len(source.paths))
	}
}

// TestRegistrationGivesWayToARefreshPublishedMidRead lets a refresh
// publish during a registration's read: the refresh's observation stays.
func TestRegistrationGivesWayToARefreshPublishedMidRead(t *testing.T) {
	ctx := context.Background()
	source := &attachingSource{}
	bucket := newRegistrationBucket(t, true, source, "runs/")
	source.attach = func(ctx context.Context) error {
		_, err := bucket.store.PublishPathRefresh(ctx, bucket.id, bucket.fullRead("runs/"))
		return err
	}

	if _, err := bucket.refresher.ObserveFirst(ctx, bucket.id, "runs/", registrationKey(t, bucket.store, bucket.id, "runs/"), true); err != nil {
		t.Fatal(err)
	}
	runs, err := bucket.store.GetRegisteredPath(ctx, bucket.id.Owner(), "runs/")
	if err != nil || runs.Observation == nil || runs.Observation.Coverage != observation.CoverageFull {
		t.Fatalf("path after a refresh published mid-read = (%+v, %v), want the refresh's full observation", runs.Observation, err)
	}
}

// TestRegistrationObservesThePathAlone registers a parent of a path that
// has a full observation: the parent's first observation reads and
// publishes the parent alone, so the child keeps its observation and its
// refresh generation.
func TestRegistrationObservesThePathAlone(t *testing.T) {
	ctx := context.Background()
	source := &truncatingSource{}
	bucket := newRegistrationBucket(t, true, source, "runs/child/")
	child := bucket.observeFully(t, "runs/child/")
	if _, err := bucket.store.ApplyRegistrationsAtomically(ctx, bucket.id, []storage.RegistrationWrite{{Path: "runs/"}}, bucket.now); err != nil {
		t.Fatal(err)
	}

	if _, err := bucket.refresher.ObserveFirst(ctx, bucket.id, "runs/", registrationKey(t, bucket.store, bucket.id, "runs/"), true); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(source.paths, [][]string{{"runs/"}}) {
		t.Fatalf("paths read = %v, want the registered path alone", source.paths)
	}
	kept, err := bucket.store.GetRegisteredPath(ctx, bucket.id.Owner(), "runs/child/")
	if err != nil || kept.Observation == nil || kept.Observation.Coverage != observation.CoverageFull || kept.Observation.Stats.Bytes != 100 {
		t.Fatalf("child after its parent's registration = (%+v, %v), want its full observation kept", kept.Observation, err)
	}
	if claim, err := bucket.store.ClaimRegistrationObservation(ctx, bucket.id, "runs/child/", 0, true); err != nil || claim.Generation != child {
		t.Fatalf("child generation = (%d, %v), want %d: nothing in flight superseded", claim.Generation, err, child)
	}
}

// TestRegistrationOfAnObservedPathReadsNothing leaves a path that already
// has an observation as it is: the first observation reads no source.
func TestRegistrationOfAnObservedPathReadsNothing(t *testing.T) {
	ctx := context.Background()
	source := &truncatingSource{}
	bucket := newRegistrationBucket(t, true, source, "runs/")
	bucket.observeFully(t, "runs/")

	if _, err := bucket.refresher.ObserveFirst(ctx, bucket.id, "runs/", registrationKey(t, bucket.store, bucket.id, "runs/"), true); err != nil {
		t.Fatal(err)
	}
	if len(source.paths) != 0 {
		t.Fatalf("reads of an observed path = %v, want none", source.paths)
	}
}

// registrationKey is the key of path's registration in store, which a
// store gives every registration: a zero key, which claims whatever
// registration the path has, fails the test.
func registrationKey(t *testing.T, store *storesqlite.Store, id extid.StorageID, path string) storage.RegistrationKey {
	t.Helper()
	state, err := store.GetMetadataState(context.Background(), id.Owner(), path)
	if err != nil || state.Registration == nil || state.RegistrationKey == 0 {
		t.Fatalf("registration of %q = %+v, key %d, %v", path, state.Registration, state.RegistrationKey, err)
	}
	return state.RegistrationKey
}

// importedListing is an imported inventory of id, a whole listing that
// ended at listed, with a manifest and location named for inventoryID.
func importedListing(id extid.StorageID, inventoryID extid.Payload, listed time.Time) storage.ExternalInventory {
	manifest := strings.Repeat(fmt.Sprintf("%02x", inventoryID[0]), 32)
	return storage.ExternalInventory{
		ID:         inventoryID,
		StorageID:  id,
		Location:   "/listings/" + manifest[:2],
		ImportedAt: listed,
		Result:     storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingStartedAt: &listed, FileCount: new(int64(0)), ListingFinishedAt: listed, ManifestSHA256: manifest},
	}
}

// putInUse imports row and puts it in use as commitInventory does, when
// its listing ended, and answers its handle.
func putInUse(t *testing.T, store *storesqlite.Store, row storage.ExternalInventory) storage.InventoryHandleRecord {
	t.Helper()
	ctx := context.Background()
	if _, _, err := store.InsertExternalInventory(ctx, row); err != nil {
		t.Fatal(err)
	}

	// A read that captured no path keeps every registered path as it is.
	listed, manifest := row.Result.ListingFinishedAt, row.Result.ManifestSHA256
	use := storage.InventoryUse{
		StorageID:   row.StorageID,
		InventoryID: row.ID,
		Handle:      storage.InventoryHandleRecord{Location: row.Location, PublishedAt: listed, ManifestSHA256: manifest},
		Read:        storage.PathRead{StorageID: row.StorageID, Source: storage.ObservationSourceInventory, InventoryID: &row.ID, Run: manifest, BeganAt: listed, EndedAt: listed, Captured: map[string]bool{}},
	}
	if result, err := store.PutInventoryInUse(ctx, use, listed); err != nil || result.Refusal != nil {
		t.Fatalf("put inventory in use = (%+v, %v)", result, err)
	}
	return storage.InventoryHandleRecord{InventoryID: &row.ID, Location: row.Location, PublishedAt: listed, ManifestSHA256: manifest}
}

// swappingInventory is a Filesystem's inventories as a stub: reading the
// first one puts another in use, as an import landing mid-read does.
type swappingInventory struct {
	storage.RefreshResolver
	first   string
	swap    func()
	missing bool
	live    int
}

func (resolver *swappingInventory) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	resolver.live++
	return nil, errors.New("the test binds no live observer")
}

func (resolver *swappingInventory) ResolveInventory(_ context.Context, _ extid.StorageID, _ storage.RefreshBinding, handle storage.InventoryHandleRecord) (observation.MultiSource, error) {
	return inventoryRead{resolver: resolver, handle: handle}, nil
}

// inventoryRead reads one of swappingInventory's datasets: the first has
// 3 bytes at each path, or nothing when missing, and any other 900.
type inventoryRead struct {
	resolver *swappingInventory
	handle   storage.InventoryHandleRecord
}

func (read inventoryRead) ObserveMany(_ context.Context, _ observation.Target, paths []string, _ observation.Limits) ([]observation.TargetResult, error) {
	resolver := read.resolver
	first := read.handle.Location == resolver.first
	if first {
		resolver.swap()
	}

	results := make([]observation.TargetResult, len(paths))
	for index, path := range paths {
		if resolver.missing && first {
			results[index] = observation.TargetResult{Path: path}
			continue
		}
		results[index] = directoryObservation(path, read.handle.PublishedAt)
		results[index].Result.Stats = &observation.Stats{Count: 1, Bytes: 900}
		if first {
			results[index].Result.Stats.Bytes = 3
		}
	}
	return results, nil
}

// TestRegistrationRereadsAnInventoryReplacedMidRead replaces the
// inventory in use while a registration reads it, whether or not the
// replaced inventory has the path: its figures are not published, and the
// path gets the figures of the inventory in use instead of a live read or
// none, for a single registration and a batch item alike.
func TestRegistrationRereadsAnInventoryReplacedMidRead(t *testing.T) {
	for _, missing := range []bool{false, true} {
		for _, live := range []bool{true, false} {
			ctx := context.Background()
			fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{LiveListing: true})
			if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "dir"}}, fixture.now); err != nil {
				t.Fatal(err)
			}
			first := putInUse(t, fixture.store, importedListing(fixture.id, extid.Payload{1}, fixture.now.Add(-time.Hour)))
			var second storage.InventoryHandleRecord
			resolver := &swappingInventory{first: first.Location, missing: missing}
			resolver.swap = func() {
				second = putInUse(t, fixture.store, importedListing(fixture.id, extid.Payload{2}, fixture.now.Add(-30*time.Minute)))
				resolver.swap = func() {}
			}

			if _, err := fixture.refresher(resolver).ObserveFirst(ctx, fixture.id, "dir", registrationKey(t, fixture.store, fixture.id, "dir"), live); err != nil {
				t.Fatal(err)
			}
			dir, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "dir")
			if err != nil || dir.Observation == nil || dir.Observation.Run != second.ManifestSHA256 || dir.Observation.Stats.Bytes != 900 {
				t.Fatalf("missing %t, live %t: path after its inventory was replaced = (%+v, %v), want the figures of the inventory in use", missing, live, dir.Observation, err)
			}
			if resolver.live != 0 {
				t.Fatalf("missing %t, live %t: live reads = %d, want none", missing, live, resolver.live)
			}
		}
	}
}

// claimHook is the record's store with a step, before, run ahead of
// each claim of a first observation after the first.
type claimHook struct {
	*storesqlite.Store
	claims int
	before func()
}

func (store *claimHook) ClaimRegistrationObservation(ctx context.Context, id extid.StorageID, path string, key storage.RegistrationKey, replace bool) (storage.FirstObservationClaim, error) {
	store.claims++
	if store.claims > 1 {
		store.before()
	}
	return store.Store.ClaimRegistrationObservation(ctx, id, path, key, replace)
}

// TestRegistrationKeepsItsFirstClaimAcrossAnInventoryChange observes a
// path by no key: its read of the inventory in use puts another in use,
// so the publish is refused and the source chosen again, and before the
// next claim another call removes the path, or removes and registers it
// again unobserved. The retry claims the registration its first claim
// found, by its key, and publishes nothing: ErrRegistrationGone.
func TestRegistrationKeepsItsFirstClaimAcrossAnInventoryChange(t *testing.T) {
	for _, again := range []bool{true, false} {
		ctx := context.Background()
		fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{LiveListing: true})
		if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "dir"}}, fixture.now); err != nil {
			t.Fatal(err)
		}
		first := putInUse(t, fixture.store, importedListing(fixture.id, extid.Payload{1}, fixture.now.Add(-time.Hour)))
		resolver := &swappingInventory{first: first.Location}
		resolver.swap = func() {
			putInUse(t, fixture.store, importedListing(fixture.id, extid.Payload{2}, fixture.now.Add(-30*time.Minute)))
			resolver.swap = func() {}
		}
		store := &claimHook{Store: fixture.store, before: func() {}}
		store.before = func() {
			store.before = func() {}
			if _, err := fixture.store.UnregisterPath(ctx, storage.NamedStorage{ID: fixture.id}, "dir", true, func(storage.MetadataState) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if !again {
				return
			}
			if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "dir"}}, fixture.now); err != nil {
				t.Fatal(err)
			}
		}
		clock := func() time.Time { return fixture.now }
		refresher := storage.NewRefresher(store, resolver, teststorage.New(fixture.store, storage.Machine{}, storage.Readers{}, clock, nil), clock)

		if _, err := refresher.ObserveFirst(ctx, fixture.id, "dir", 0, true); !errors.Is(err, storage.ErrRegistrationGone) {
			t.Fatalf("registered again %t: observation = %v, want ErrRegistrationGone", again, err)
		}
		if store.claims != 2 {
			t.Fatalf("registered again %t: %d claims, want 2", again, store.claims)
		}
		if !again {
			continue
		}
		dir, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "dir")
		if err != nil || dir.Observation != nil {
			t.Fatalf("the other call's registration = (%+v, %v), want it unobserved", dir.Observation, err)
		}
	}
}

// TestRegistrationPublishesNothingForAnInventoryMiss leaves a path the
// inventory in use reports missing unobserved, never absent, where it may
// not be read live.
func TestRegistrationPublishesNothingForAnInventoryMiss(t *testing.T) {
	ctx := context.Background()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{})
	if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "gone"}}, fixture.now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	listed := fixture.now.Add(-time.Hour)
	putInUse(t, fixture.store, importedListing(fixture.id, extid.Payload{1}, listed))
	missing := inventoryStubResolver{observe: func(paths []string) []observation.TargetResult {
		results := make([]observation.TargetResult, len(paths))
		for index, path := range paths {
			results[index] = directoryObservation(path, listed)
			results[index].Result.Kind, results[index].Result.Stats = observation.KindAbsent, nil
		}
		return results
	}}

	for _, live := range []bool{false, true} {
		if _, err := fixture.refresher(missing).ObserveFirst(ctx, fixture.id, "gone", registrationKey(t, fixture.store, fixture.id, "gone"), live); err != nil {
			t.Fatal(err)
		}
	}
	gone, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "gone")
	if err != nil || gone.Observation != nil {
		t.Fatalf("path the inventory lacks = (%+v, %v), want it unobserved", gone.Observation, err)
	}
}

// TestRegistrationOnAnotherMachineWithoutAnInventoryReadsNothing leaves a
// path registered on a Filesystem whose tree is on another machine, with
// no inventory, unobserved without an error: nothing may be read.
func TestRegistrationOnAnotherMachineWithoutAnInventoryReadsNothing(t *testing.T) {
	ctx := context.Background()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{LiveListing: true, Machine: storage.MachineRef{Name: "laptop"}})
	if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "dir"}}, fixture.now); err != nil {
		t.Fatal(err)
	}

	if _, err := fixture.refresher(inventoryStubResolver{}).ObserveFirst(ctx, fixture.id, "dir", registrationKey(t, fixture.store, fixture.id, "dir"), true); err != nil {
		t.Fatalf("registration on another machine = %v, want nothing read and no error", err)
	}
	dir, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "dir")
	if err != nil || dir.Observation != nil {
		t.Fatalf("path on another machine = (%+v, %v), want it unobserved", dir.Observation, err)
	}
}
