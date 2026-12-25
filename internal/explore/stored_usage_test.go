// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// The record's count of a path: a child folder the nearest registered
// path's profile names has its own count; a folder
// it does not name is bounded by what the list leaves unnamed, or one
// object when that is a folder holding only its own key; an exact key
// holds one object at most; and a path with no profile above it has the
// inventory's count, the root's own.
func TestStoredFiguresCountAPathByTheProfileAbove(t *testing.T) {
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	named := func(name string, files int64) usage.ProfileChild {
		return usage.ProfileChild{Name: name, ProfileMeasure: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: files}}}
	}
	inventory := int64(5_000_000)
	root := usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 5_000_000}}}
	root.Direct.Files = 1_500_000
	root.Children = usage.ProfileChildren{Top: []usage.ProfileChild{named("small/", 500), named("big/", 3_000_000)}, Other: usage.ProfileCount{Files: 0}, Folders: 2}
	figures := storage.StoredFigures{Profiles: map[string]usage.Profile{"": root}, InventoryFiles: &inventory}

	for _, test := range []struct {
		path  string
		files int64
		exact bool
	}{
		{"", 5_000_000, true},
		{"small/", 500, true},
		{"small/deeper/", 500, false},
		{"big/", 3_000_000, true},
		{"tiny/", 1, false},
		{"file.txt", 1, false},
	} {
		files, exact := storedFiguresFiles(figures, bucket, test.path)
		if files == nil || *files != test.files || exact != test.exact {
			t.Errorf("%q: %v, %t; want %d, %t", test.path, files, exact, test.files, test.exact)
		}
	}

	if files, exact := storedFiguresFiles(storage.StoredFigures{InventoryFiles: &inventory}, bucket, "a/"); files == nil || *files != inventory || exact {
		t.Errorf("no profile: %v, %t; want the inventory's count, not the path's own", files, exact)
	}
}

// profiledRecord is a record of one Bucket whose inventory in use has
// stored totals that hold the root's profile.
type profiledRecord struct {
	Store
	figures storage.StoredFigures
	handle  storage.InventoryHandleRecord
}

func (record profiledRecord) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return record.handle, true, nil
}

func (record profiledRecord) GetInventoryRecord(_ context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	return storage.InventoryRecord{ID: id, Result: &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ManifestSHA256: record.handle.ManifestSHA256}}, nil
}

func (record profiledRecord) GetBucketByID(_ context.Context, id extid.Payload) (storage.BucketRecord, error) {
	return storage.BucketRecord{ID: id, Provider: storage.BucketProviderS3, Name: "example-stored", Options: map[string]string{"region": "us-east-1"}}, nil
}

func (record profiledRecord) StoredFigures(context.Context, extid.StorageID, string, bool) (storage.StoredFigures, error) {
	return record.figures, nil
}

func (record profiledRecord) ListUsageRegistrations(context.Context, extid.StorageID, string) ([]storage.Registration, error) {
	return nil, nil
}

// listingUsage reads a listing of three objects of one byte each.
type listingUsage struct {
	StorageUsageSource
	read *bool
}

// UsageLimits are the defaults, and BucketFiles places no object: a usage
// report reads the whole listing.
func (listingUsage) UsageLimits() UsageLimits {
	return UsageLimits{Rows: UsageReadLimit, Folders: UsageFolderLimit}
}

func (listingUsage) BucketFiles(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string) (*int64, error) {
	return nil, nil
}

func (source listingUsage) BucketUsage(context.Context, storage.BucketRecord, StorageUsageRequest) (usage.Result, usage.Run, error) {
	*source.read = true
	files := usage.Measure{Objects: 3, Bytes: 3}
	return usage.Result{Scoped: files, Total: files, Direct: files, Unregistered: files}, usage.Run{}, nil
}

func (listingUsage) FilesystemUsage(context.Context, storage.FilesystemRecord, StorageUsageRequest) (usage.Result, usage.Run, error) {
	return usage.Result{}, usage.Run{}, errors.New("not a Filesystem")
}

// A usage report of a Bucket answers from the stored totals only while
// they are complete, counted for the inventory in use at its version and
// for the paths registered now. Otherwise it reads the listing, though the
// record still holds a profile of the path.
func TestUsageAnswersFromCompleteStoredTotalsOnly(t *testing.T) {
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	inventory := extid.Payload{2}
	handle := storage.InventoryHandleRecord{InventoryID: &inventory, ManifestSHA256: "m"}
	profile := usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 7, Bytes: 70}}}

	for _, test := range []struct {
		name     string
		complete bool
		files    int64
		read     bool
	}{
		{"complete", true, 7, false},
		{"not complete", false, 3, true},
	} {
		figures := storage.StoredFigures{
			InventoryID:    &inventory,
			ManifestSHA256: "m",
			Complete:       test.complete,
			Registered:     true,
			Profiles:       map[string]usage.Profile{"": profile},
		}
		var read bool
		service := newTestService(profiledRecord{figures: figures, handle: handle}, Readers{Usages: listingUsage{read: &read}}, nil)
		summary, err := service.Summarize(t.Context(), bucket, "", UsageQuery{})
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if summary.Subtree.Files != test.files || read != test.read {
			t.Errorf("%s: %d files, listing read %t; want %d, %t", test.name, summary.Subtree.Files, read, test.files, test.read)
		}
	}
}
