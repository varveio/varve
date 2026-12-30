// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	reconcile "github.com/varveio/varve/internal/observation"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// TestExternalInventoryThatLeftSomethingOutTruncatesWhatItFound puts in
// use an external inventory that left something out, as a manifest that
// excludes a directory below a folder does, while the reader finds the
// folder full. A refresh with require_full refuses it and publishes
// nothing; the first read and a refresh without it publish the folder
// truncated, as du on the same inventory says it is.
func TestExternalInventoryThatLeftSomethingOutTruncatesWhatItFound(t *testing.T) {
	ctx := context.Background()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{})
	registered := fixture.now.Add(-2 * time.Hour)
	if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "visible"}}, registered); err != nil {
		t.Fatal(err)
	}
	listed := fixture.now.Add(-time.Hour)
	putTruncatedInUse(t, fixture, extid.Payload{1}, listed)
	refresher := fixture.refresher(fullInventory(listed))
	fromInventory := storage.EntrySourceInventory

	requireFull := true
	_, err := refresher.RefreshPath(ctx, fixture.id, "visible", storage.PathRefreshRequest{Source: &fromInventory, RequireFull: &requireFull})
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeIncompleteCoverage {
		t.Fatalf("refresh with require_full = %v, want INCOMPLETE_COVERAGE", err)
	}
	visible, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "visible")
	if err != nil || visible.Observation != nil {
		t.Fatalf("path after the refused refresh = (%+v, %v), want it unobserved", visible.Observation, err)
	}

	first, err := refresher.ObserveFirst(ctx, fixture.id, "visible", registrationKey(t, fixture.store, fixture.id, "visible"), false)
	if err != nil || first == nil || first.Coverage != reconcile.CoverageTruncated {
		t.Fatalf("first read = (%+v, %v), want a truncated observation", first, err)
	}

	result, err := refresher.RefreshPath(ctx, fixture.id, "visible", storage.PathRefreshRequest{Source: &fromInventory})
	if err != nil || result.UpdatedCount != 1 {
		t.Fatalf("refresh = (%+v, %v), want the path updated", result, err)
	}
	visible, err = fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "visible")
	if err != nil || visible.Observation == nil || visible.Observation.Coverage != reconcile.CoverageTruncated {
		t.Fatalf("path after the refresh = (%+v, %v), want it truncated", visible.Observation, err)
	}
}

// TestManagedInventoryThatLeftSomethingOutKeepsWhatItFound puts in use a
// managed listing that left something out, which records where, as the
// top of another mount: a path its reader finds full is published full,
// and require_full accepts it.
func TestManagedInventoryThatLeftSomethingOutKeepsWhatItFound(t *testing.T) {
	ctx := context.Background()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{})
	if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "visible"}}, fixture.now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	listed := fixture.now.Add(-time.Hour)
	putManagedTruncatedInUse(t, fixture, extid.Payload{1}, listed)
	fromInventory := storage.EntrySourceInventory
	requireFull := true

	result, err := fixture.refresher(fullInventory(listed)).RefreshPath(ctx, fixture.id, "visible", storage.PathRefreshRequest{Source: &fromInventory, RequireFull: &requireFull})
	if err != nil || result.UpdatedCount != 1 {
		t.Fatalf("refresh with require_full = (%+v, %v), want the path updated", result, err)
	}
	visible, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "visible")
	if err != nil || visible.Observation == nil || visible.Observation.Coverage != reconcile.CoverageFull {
		t.Fatalf("path after the refresh = (%+v, %v), want it full", visible.Observation, err)
	}
}

// TestExternalInventoryThatLeftSomethingOutTruncatesPathsRegisteredLater
// prepares putting in use an external inventory that left something out,
// registers a folder, and then puts it in use: the write transaction
// reads the folder too, and publishes it truncated like the paths the
// preparation captured.
func TestExternalInventoryThatLeftSomethingOutTruncatesPathsRegisteredLater(t *testing.T) {
	ctx := context.Background()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{})
	listed := fixture.now.Add(-time.Hour)
	inventoryID := extid.Payload{1}
	row := storage.ExternalInventory{
		ID:         inventoryID,
		StorageID:  fixture.id,
		Location:   "/listings/gap",
		ImportedAt: listed,
		Result:     truncatedResult(listed),
	}
	if _, _, err := fixture.store.InsertExternalInventory(ctx, row); err != nil {
		t.Fatal(err)
	}
	record, err := fixture.store.GetInventoryRecord(ctx, inventoryID)
	if err != nil {
		t.Fatal(err)
	}

	use, err := fixture.refresher(fullInventory(listed)).PrepareInventoryUse(ctx, storage.UsableInventory{Record: record}, row.Location)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "late"}}, fixture.now); err != nil {
		t.Fatal(err)
	}
	if result, err := fixture.store.PutInventoryInUse(ctx, use, fixture.now); err != nil || result.Refusal != nil {
		t.Fatalf("put inventory in use = (%+v, %v)", result, err)
	}

	late, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "late")
	if err != nil || late.Observation == nil || late.Observation.Coverage != reconcile.CoverageTruncated {
		t.Fatalf("path registered after the preparation = (%+v, %v), want it truncated", late.Observation, err)
	}
}

// recordFailingStore fails to read the record of any inventory with
// failure.
type recordFailingStore struct {
	*storesqlite.Store
	failure error
}

func (store recordFailingStore) GetInventoryRecord(context.Context, extid.Payload) (storage.InventoryRecord, error) {
	return storage.InventoryRecord{}, store.failure
}

// TestAnInternalFailureToReadWhoOwnsAnInventoryIsNoRefusalOfIt reads an
// inventory that left something out while the record, which says who owns
// it, answers INTERNAL. The listing itself was read, so each read of it
// answers that failure and not INVENTORY_NOT_USABLE, which an automatic
// use would record as the inventory's use_error.
func TestAnInternalFailureToReadWhoOwnsAnInventoryIsNoRefusalOfIt(t *testing.T) {
	ctx := t.Context()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{})
	if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "visible"}}, fixture.now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	listed := fixture.now.Add(-time.Hour)
	inventoryID := extid.Payload{1}
	putTruncatedInUse(t, fixture, inventoryID, listed)
	record, err := fixture.store.GetInventoryRecord(ctx, inventoryID)
	if err != nil {
		t.Fatal(err)
	}

	internal := apierr.New(apierr.CodeInternal, "the record could not be read", nil)
	failing := recordFailingStore{Store: fixture.store, failure: internal}
	clock := func() time.Time { return fixture.now }
	refresher := storage.NewRefresher(failing, fullInventory(listed), teststorage.New(fixture.store, storage.Machine{}, storage.Readers{}, clock, nil), clock)

	for name, read := range map[string]func() error{
		"use": func() error {
			_, err := refresher.PrepareInventoryUse(ctx, storage.UsableInventory{Record: record}, *record.Location)
			return err
		},
		"refresh from the inventory in use": func() error {
			_, err := refresher.RefreshPath(ctx, fixture.id, "visible", storage.PathRefreshRequest{Source: new(storage.EntrySourceInventory)})
			return err
		},
	} {
		err := read()
		if _, refused := storage.UseRefusal(err); err != internal || refused {
			t.Errorf("%s = %v, refused %t; want the failure itself", name, err, refused)
		}
	}
}

// fullInventory is a reader that finds a full directory, listed then, at
// every path it is asked for.
func fullInventory(listed time.Time) inventoryStubResolver {
	return inventoryStubResolver{observe: func(paths []string) []reconcile.TargetResult {
		results := make([]reconcile.TargetResult, len(paths))
		for index, path := range paths {
			results[index] = directoryObservation(path, listed)
		}
		return results
	}}
}

// truncatedUse puts inventoryID, a listing of the fixture's Filesystem
// that left something out and ended at listed, in use, with a read that
// captured no path.
func truncatedUse(fixture filesystemInventoryFixture, inventoryID extid.Payload, listed time.Time) *storage.InventoryUse {
	manifest := strings.Repeat("b", 64)
	return &storage.InventoryUse{
		StorageID:   fixture.id,
		InventoryID: inventoryID,
		Handle:      storage.InventoryHandleRecord{Location: "/listings/gap", PublishedAt: listed, ManifestSHA256: manifest},
		Read:        storage.PathRead{StorageID: fixture.id, Source: storage.ObservationSourceInventory, InventoryID: &inventoryID, Run: manifest, BeganAt: listed, EndedAt: listed, LeftOut: true, Captured: map[string]bool{}},
	}
}

// truncatedResult is the result of a listing that left something out and
// ended at listed.
func truncatedResult(listed time.Time) storage.InventoryResult {
	return storage.InventoryResult{Coverage: storage.InventoryCoverageTruncated, ListingStartedAt: &listed, FileCount: new(int64(0)), ListingFinishedAt: listed, ManifestSHA256: strings.Repeat("b", 64)}
}

// putTruncatedInUse imports inventoryID as an external inventory that
// left something out, and puts it in use.
func putTruncatedInUse(t *testing.T, fixture filesystemInventoryFixture, inventoryID extid.Payload, listed time.Time) {
	t.Helper()
	ctx := context.Background()
	use := truncatedUse(fixture, inventoryID, listed)
	row := storage.ExternalInventory{
		ID:         inventoryID,
		StorageID:  fixture.id,
		Location:   use.Handle.Location,
		ImportedAt: listed,
		Result:     truncatedResult(listed),
	}
	if _, _, err := fixture.store.InsertExternalInventory(ctx, row); err != nil {
		t.Fatal(err)
	}

	if result, err := fixture.store.PutInventoryInUse(ctx, *use, listed); err != nil || result.Refusal != nil {
		t.Fatalf("put inventory in use = (%+v, %v)", result, err)
	}
}

// putManagedTruncatedInUse lists inventoryID as a managed inventory that
// left something out, and settles it in use.
func putManagedTruncatedInUse(t *testing.T, fixture filesystemInventoryFixture, inventoryID extid.Payload, listed time.Time) {
	t.Helper()
	ctx := context.Background()
	fixture.store.SetListingHome(t.TempDir())
	if _, created, err := fixture.store.InsertPendingInventory(ctx, storage.PendingInventory{ID: inventoryID, StorageID: fixture.id, RequestedAt: listed}); err != nil || !created {
		t.Fatalf("insert pending inventory = (%t, %v)", created, err)
	}
	if started, err := fixture.store.StartInventoryAttempt(ctx, inventoryID, 1, listed); err != nil || !started {
		t.Fatalf("start inventory attempt = (%t, %v)", started, err)
	}

	result := truncatedResult(listed)
	settlement := storage.ListingSettlement{
		ID:         inventoryID,
		StorageID:  fixture.id,
		Attempt:    1,
		Status:     storage.InventoryCompleted,
		FinishedAt: listed,
		Result:     &result,
		Use:        truncatedUse(fixture, inventoryID, listed),
	}
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	if settled, _, err := fixture.store.SettleListing(ctx, settlement, "", noFolders); err != nil || !settled {
		t.Fatalf("settle listing = (%t, %v)", settled, err)
	}
}

// TestNamedManagedInventoryKeepsSiblingCoverage reads the same managed
// listing in use and by name. Its only omission is below mnt on device 2.
func TestNamedManagedInventoryKeepsSiblingCoverage(t *testing.T) {
	ctx := t.Context()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{})
	if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: "good"}}, fixture.now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	listed := fixture.now.Add(-time.Hour)
	inventoryID := extid.Payload{1}
	putManagedTruncatedInUse(t, fixture, inventoryID, listed)
	record, err := fixture.store.GetInventoryRecord(ctx, inventoryID)
	if err != nil {
		t.Fatal(err)
	}
	named := storage.NamedListing{
		Inventory: storage.UsableInventory{Record: record},
		Location:  truncatedUse(fixture, inventoryID, listed).Handle.Location,
	}

	blocks, links := int64(4096), uint32(1)
	good := listing.Entry{Key: []byte("good/"), Kind: listing.KindDir, Device: new(uint64(1)), AllocatedBytes: &blocks}
	file := listing.Entry{Key: []byte("good/file"), Kind: listing.KindFile, Device: good.Device, AllocatedBytes: &blocks, Links: &links}
	mount := listing.Entry{Key: []byte("mnt/"), Kind: listing.KindDir, Device: new(uint64(2)), AllocatedBytes: &blocks}
	resolver := siblingMountListing{entries: []listing.Entry{good, file, mount}}
	refresher := fixture.refresher(resolver)

	fromInventory, requireFull := storage.EntrySourceInventory, true
	if _, err := refresher.RefreshPath(ctx, fixture.id, "good", storage.PathRefreshRequest{Source: &fromInventory, RequireFull: &requireFull}); err != nil {
		t.Fatalf("refresh from inventory in use = %v, want success", err)
	}
	if _, err := refresher.RefreshNamed(ctx, fixture.id, "good", named, true); err != nil {
		t.Errorf("named refresh with require_full = %v, want success", err)
	}
	if _, err := refresher.RefreshNamed(ctx, fixture.id, "good", named, false); err != nil {
		t.Fatalf("named refresh = %v, want success", err)
	}
	goodPath, err := fixture.store.GetRegisteredPath(ctx, fixture.id.Owner(), "good")
	if err != nil {
		t.Fatal(err)
	}
	observation := goodPath.Observation
	if observation == nil || observation.Coverage != reconcile.CoverageFull || observation.Stats == nil || observation.Stats.Count != 1 {
		t.Errorf("good after named refresh = %+v, want full coverage of one file", observation)
	}
}

// siblingMountListing serves synthetic listing rows to the real Filesystem
// reader so the test does not need to mount a device.
type siblingMountListing struct {
	storage.RefreshResolver
	entries []listing.Entry
}

func (entries siblingMountListing) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (reconcile.MultiSource, error) {
	return nil, errors.New("the test binds no live observer")
}

func (entries siblingMountListing) ResolveInventory(_ context.Context, _ extid.StorageID, _ storage.RefreshBinding, handle storage.InventoryHandleRecord) (reconcile.MultiSource, error) {
	return siblingMountReader{localfs.Inventory{Lister: entries, ListedAt: handle.PublishedAt}}, nil
}

type siblingMountReader struct {
	inventory localfs.Inventory
}

func (reader siblingMountReader) ObserveMany(ctx context.Context, target reconcile.Target, paths []string, _ reconcile.Limits) ([]reconcile.TargetResult, error) {
	return localfs.ObserveInventory(ctx, reader.inventory, target, paths, "test")
}

func (entries siblingMountListing) ResolveNamedListing(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, handle storage.InventoryHandleRecord) (reconcile.MultiSource, error) {
	return entries.ResolveInventory(ctx, id, binding, handle)
}

func (entries siblingMountListing) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	var page listing.Page
	for _, entry := range entries.entries {
		key, under := strings.CutPrefix(string(entry.Key), string(request.Prefix))
		if under && key != "" && !strings.Contains(strings.TrimSuffix(key, "/"), "/") {
			page.Entries = append(page.Entries, entry)
		}
	}
	return page, nil
}

func (entries siblingMountListing) Lookup(_ context.Context, key []byte) (listing.LookupResult, error) {
	for _, entry := range entries.entries {
		if string(entry.Key) == string(key) || string(entry.Key) == string(key)+"/" {
			return listing.LookupResult{State: listing.LookupPresent, Entry: &entry}, nil
		}
	}
	return listing.LookupResult{State: listing.LookupAbsent}, nil
}

func (entries siblingMountListing) Walk(_ context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	for _, entry := range entries.entries {
		if strings.HasPrefix(string(entry.Key), string(request.Prefix)) {
			if err := emit(listing.WalkBatch{Entries: []listing.Entry{entry}}); err != nil {
				return listing.WalkSummary{}, err
			}
		}
	}
	return listing.WalkSummary{}, nil
}

func (entries siblingMountListing) Close() error { return nil }
