// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/usage"
)

// inventoryStubResolver binds a Filesystem's attached inventory as observe,
// or refuses it with refusal.
type inventoryStubResolver struct {
	storage.RefreshResolver
	refusal error
	observe func(paths []string) []observation.TargetResult
}

func (resolver inventoryStubResolver) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	return nil, errors.New("the test binds no live observer")
}

func (resolver inventoryStubResolver) ResolveInventory(context.Context, extid.StorageID, storage.RefreshBinding, storage.InventoryHandleRecord) (observation.MultiSource, error) {
	if resolver.refusal != nil {
		return nil, resolver.refusal
	}
	return resolver, nil
}

func (inventoryStubResolver) CheckListing(_ context.Context, _ storage.RefreshBinding, handle storage.InventoryHandleRecord) (time.Time, error) {
	return handle.PublishedAt, nil
}

func (inventoryStubResolver) ListingSpace(_ context.Context, handle storage.InventoryHandleRecord) (*usage.FilesystemSpace, error) {
	return handle.Space, nil
}

func (inventoryStubResolver) ListingOnDevice(context.Context, storage.RefreshBinding, storage.InventoryHandleRecord, *uint64, *storage.VolumeID) (bool, error) {
	return true, nil
}

func (resolver inventoryStubResolver) ObserveMany(_ context.Context, _ observation.Target, paths []string, _ observation.Limits) ([]observation.TargetResult, error) {
	return resolver.observe(paths), nil
}

// filesystemInventoryFixture is a record with one Filesystem. A machine is
// written to its row directly, as the record importer writes it: no
// portable operation creates such a Filesystem.
type filesystemInventoryFixture struct {
	store *storesqlite.Store
	id    extid.StorageID
	now   time.Time
}

func newFilesystemInventoryFixture(t *testing.T, record storage.FilesystemRecord) filesystemInventoryFixture {
	t.Helper()
	ctx := context.Background()
	database := filepath.Join(t.TempDir(), "varve.db")
	store := openTestStore(ctx, t, database)

	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()
	record.ID, record.Slug, record.DeclaredLocator, record.CurrentLocator = extid.Payload{7}, new("work"), locator, locator
	record.CreatedAt, record.UpdatedAt = now, now
	addRecordedVolume(t, ctx, store, record)
	if record.Machine.Name != "" {
		moveToMachine(t, database, record.ID, record.Machine.Name)
	}

	return filesystemInventoryFixture{store: store, id: extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: record.ID}}, now: now}
}

func (fixture filesystemInventoryFixture) refresher(resolver storage.RefreshResolver) *storage.Refresher {
	clock := func() time.Time { return fixture.now }
	return storage.NewRefresher(fixture.store, resolver, teststorage.New(fixture.store, storage.Machine{}, storage.Readers{}, clock, nil), clock)
}

func directoryObservation(path string, observedAt time.Time) observation.TargetResult {
	result := observation.Result{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Consistency: observation.ConsistencyBestEffort, Stats: &observation.Stats{}, StartedAt: observedAt, ObservedAt: observedAt, Producer: "test", ProducerVersion: "v1"}
	return observation.TargetResult{Path: path, Meaningful: true, Result: result}
}
