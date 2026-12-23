// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
)

// uncountedUsage is a Filesystem usage report of one file that leaves out
// uncounted entries the listing could not identify, from a listing that
// could not read unread entries.
type uncountedUsage struct {
	explore.StorageUsageSource
	uncounted, unread int64
}

func (uncountedUsage) UsageLimits() explore.UsageLimits {
	return explore.UsageLimits{Rows: explore.UsageReadLimit, Folders: explore.UsageFolderLimit}
}

func (uncountedUsage) BucketUsage(context.Context, storage.BucketRecord, explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	return usage.Result{}, usage.Run{}, errors.New("not a Bucket")
}

func (source uncountedUsage) FilesystemUsage(context.Context, storage.FilesystemRecord, explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	file := usage.Measure{Objects: 1, Bytes: 10, Allocation: usage.Allocation{Bytes: 4096, Known: 1}}
	result := usage.Result{Scoped: file, Total: file, Direct: file, Unregistered: file, UncountedEntries: source.uncounted}
	return result, usage.Run{UnreadEntries: source.unread}, nil
}

// inventoryInUse is a record in which every storage has an inventory in
// use: full, or truncated by its unread entries alone.
type inventoryInUse struct {
	*storesqlite.Store
	unread int64
}

func (record inventoryInUse) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	finished := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	handle := storage.InventoryHandleRecord{InventoryID: &extid.Payload{1}, ListingFinishedAt: &finished}
	if record.unread > 0 {
		handle.UnreadEntriesOnly = &record.unread
	}
	return handle, true, nil
}

func (record inventoryInUse) GetInventoryRecord(context.Context, extid.Payload) (storage.InventoryRecord, error) {
	result := storage.InventoryResult{Coverage: storage.InventoryCoverageFull}
	if record.unread > 0 {
		result.Coverage, result.UnreadEntriesOnly = storage.InventoryCoverageTruncated, &record.unread
	}
	return storage.InventoryRecord{Result: &result}, nil
}

// newFilesystemRecord is a record of one Filesystem, on the record's machine.
func newFilesystemRecord(t *testing.T) (*storesqlite.Store, storage.Resource) {
	t.Helper()
	database := filepath.Join(t.TempDir(), "varve.db")
	store := openTestStore(t.Context(), t, database)
	everyTop := func(_ context.Context, dir string) (mounts.Location, error) {
		return mounts.Location{Point: dir}, nil
	}
	writer := teststorage.New(store, storage.Machine{
		Files:   localfs.Inspector{},
		Locate:  everyTop,
		Markers: topMarkerDisk{},
	}, storage.Readers{}, nil, nil)
	if _, err := writer.UpdateRecordMachine(t.Context(), storage.MachineUpdate{Slug: stringPointer("fixture-machine")}); err != nil {
		t.Fatal(err)
	}
	added, err := writer.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return store, added.Resource
}

// TestUsageLeavingOutUnidentifiedEntriesIsALowerBound: a usage report whose
// figures leave out entries the listing could not identify is truncated,
// beside an inventory whose coverage is full, and its unread entries are no
// longer the only reason, so no client presents its figures as exact or as
// short by the unread entries alone.
func TestUsageLeavingOutUnidentifiedEntriesIsALowerBound(t *testing.T) {
	store, filesystem := newFilesystemRecord(t)
	id := filesystem.ID()

	for _, unread := range []int64{0, 19} {
		for _, uncounted := range []int64{0, 95} {
			record := inventoryInUse{Store: store, unread: unread}
			service := teststorage.NewExplore(record, explore.Readers{Usages: uncountedUsage{uncounted: uncounted, unread: unread}}, nil)
			summary, err := service.Summarize(t.Context(), id, "", explore.UsageQuery{Depth: 1})
			if err != nil {
				t.Fatalf("%d unread, %d uncounted: %v, want the figures", unread, uncounted, err)
			}
			if summary.Subtree.Files != 1 || summary.Subtree.SizeBytes != 10 || summary.UnreadEntries != unread {
				t.Fatalf("%d unread, %d uncounted: summary = %+v, want one file of 10 bytes", unread, uncounted, summary)
			}
			if want := unread > 0 || uncounted > 0; summary.Truncated != want {
				t.Errorf("%d unread, %d uncounted: truncated = %t, want %t", unread, uncounted, summary.Truncated, want)
			}
			if onlyUnread := summary.UnreadEntriesOnly != nil; onlyUnread != (unread > 0 && uncounted == 0) {
				t.Errorf("%d unread, %d uncounted: unread entries only = %v, want it only when nothing else is left out", unread, uncounted, summary.UnreadEntriesOnly)
			}
		}
	}
}
