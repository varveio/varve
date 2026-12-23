// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore_test

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
)

// listedVersion is one version of an inventory: the files its listing
// holds, none of them unread, and the coverage its record gives it.
type listedVersion struct {
	manifest string
	files    int64
	coverage storage.InventoryCoverage
}

// movingInventory is the one inventory in use of every storage of a record.
// Its next version is published once, right after the read of an answer
// that publishAfter names.
type movingInventory struct {
	inUse, next  listedVersion
	publishAfter string
	published    bool
}

func (inventory *movingInventory) reached(read string) {
	if read == inventory.publishAfter && !inventory.published {
		inventory.published = true
		inventory.inUse, inventory.next = inventory.next, inventory.inUse
	}
}

// movingRecord is a record that has a movingInventory in use.
type movingRecord struct {
	*storesqlite.Store
	inventory *movingInventory
}

func (record movingRecord) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	defer record.inventory.reached("handle")
	finished := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	return storage.InventoryHandleRecord{
		InventoryID:       &extid.Payload{1},
		ManifestSHA256:    record.inventory.inUse.manifest,
		ListingFinishedAt: &finished,
	}, true, nil
}

func (record movingRecord) GetInventoryRecord(_ context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	version := record.inventory.inUse
	return storage.InventoryRecord{ID: id, Result: &storage.InventoryResult{Coverage: version.coverage, ManifestSHA256: version.manifest}}, nil
}

// movingUsage reads the listing of the version of a movingInventory that a
// handle names. Where the next version is published after "open", the
// manifest of the version asked for is gone when the listing is opened.
type movingUsage struct {
	explore.StorageUsageSource
	inventory *movingInventory
}

func (movingUsage) UsageLimits() explore.UsageLimits {
	return explore.UsageLimits{Rows: explore.UsageReadLimit, Folders: explore.UsageFolderLimit}
}

func (source movingUsage) read(handle storage.InventoryHandleRecord) (usage.Result, error) {
	source.inventory.reached("open")
	version := source.inventory.inUse
	if version.manifest != handle.ManifestSHA256 {
		if source.inventory.publishAfter == "open" {
			return usage.Result{}, explore.ErrInventoryMoved
		}
		version = source.inventory.next
	}
	source.inventory.reached("listing")
	files := usage.Measure{Objects: version.files, Bytes: version.files, Allocation: usage.Allocation{Bytes: version.files, Known: version.files}}
	return usage.Result{Scoped: files, Total: files, Direct: files, Unregistered: files}, nil
}

func (source movingUsage) FilesystemUsage(_ context.Context, _ storage.FilesystemRecord, request explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	result, err := source.read(*request.Handle)
	return result, usage.Run{}, err
}

func (source movingUsage) MachineUsage(_ context.Context, mounts []explore.UsageMount, _ usage.Request, _ func(string) string) (explore.MachineUsageRead, error) {
	result, err := source.read(*mounts[0].Handle)
	return explore.MachineUsageRead{Result: result, Reached: []int{0}, Contributors: []int{0}}, err
}

// TestUsageIsOfOneInventoryVersion: a usage report of a storage, or of its
// machine, gives the figures and the coverage of one inventory version,
// whenever the next version is published. A version whose listing was read
// stands. One that was gone, or replaced before its coverage was read, is
// left for the next.
func TestUsageIsOfOneInventoryVersion(t *testing.T) {
	store, filesystem := newFilesystemRecord(t)
	full := listedVersion{manifest: "a", files: 1, coverage: storage.InventoryCoverageFull}
	truncated := listedVersion{manifest: "b", files: 2, coverage: storage.InventoryCoverageTruncated}

	reports := map[string]func(*explore.Service) (explore.Summary, error){
		"storage": func(service *explore.Service) (explore.Summary, error) {
			return service.Summarize(t.Context(), filesystem.ID(), "", explore.UsageQuery{})
		},
		"machine": func(service *explore.Service) (explore.Summary, error) {
			machine := extid.NewMachineID(filesystem.Filesystem.Machine.ID)
			summary, err := service.SummarizeMachine(t.Context(), machine, "/", explore.UsageQuery{})
			return summary.Summary, err
		},
	}
	for report, summarize := range reports {
		for _, test := range []struct {
			publishAfter string
			answersNext  bool
		}{
			{"handle", true},
			{"open", true},
			{"listing", false},
		} {
			for _, versions := range [][2]listedVersion{{full, truncated}, {truncated, full}} {
				first, next := versions[0], versions[1]
				t.Run(report+"/after the "+test.publishAfter+"/"+string(first.coverage)+" to "+string(next.coverage), func(t *testing.T) {
					inventory := &movingInventory{inUse: first, next: next, publishAfter: test.publishAfter}
					service := teststorage.NewExplore(movingRecord{store, inventory}, explore.Readers{Usages: movingUsage{inventory: inventory}}, nil)
					summary, err := summarize(service)
					if err != nil {
						t.Fatal(err)
					}
					want := first
					if test.answersNext {
						want = next
					}
					if !inventory.published || summary.Subtree.Files != want.files || summary.Truncated != (want.coverage == storage.InventoryCoverageTruncated) {
						t.Fatalf("published %t, %d files, truncated %t; want %d files with coverage %s", inventory.published, summary.Subtree.Files, summary.Truncated, want.files, want.coverage)
					}
				})
			}
		}
	}
}
