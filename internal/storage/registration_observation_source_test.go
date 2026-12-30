// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// TestRegistrationReadsItsPathAloneFromTheInventory registers a path
// below which a path is registered already, on a Filesystem with an
// inventory in use: the first observation asks the inventory for the
// path alone, as TestRegistrationObservesThePathAlone shows its live read
// does.
func TestRegistrationReadsItsPathAloneFromTheInventory(t *testing.T) {
	ctx := context.Background()
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{LiveListing: true})
	for _, path := range []string{"dir/child", "dir"} {
		if _, err := fixture.store.ApplyRegistrationsAtomically(ctx, fixture.id, []storage.RegistrationWrite{{Path: path}}, fixture.now); err != nil {
			t.Fatal(err)
		}
	}
	listed := fixture.now.Add(-time.Hour)
	putInUse(t, fixture.store, importedListing(fixture.id, extid.Payload{1}, listed))
	var asked [][]string
	resolver := inventoryStubResolver{observe: func(paths []string) []observation.TargetResult {
		asked = append(asked, slices.Clone(paths))
		results := make([]observation.TargetResult, len(paths))
		for index, path := range paths {
			results[index] = directoryObservation(path, listed)
		}
		return results
	}}

	if _, err := fixture.refresher(resolver).ObserveFirst(ctx, fixture.id, "dir", registrationKey(t, fixture.store, fixture.id, "dir"), false); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(asked, [][]string{{"dir"}}) {
		t.Fatalf("the inventory was asked for %q, want [[dir]]", asked)
	}
}

// TestRegistrationKeepsOneLiveDeadline reads a registered path live while
// an inventory is attached two seconds into the read, so the publish is
// refused and the source chosen again: the second live read is given what
// is left of the first's five seconds, not five more.
func TestRegistrationKeepsOneLiveDeadline(t *testing.T) {
	ctx := context.Background()
	source := &attachingSource{}
	bucket := newRegistrationBucket(t, true, source, "runs/")
	now := bucket.now
	clock := func() time.Time { return now }
	refresher := storage.NewRefresher(bucket.store, source, teststorage.New(bucket.store, storage.Machine{}, storage.Readers{}, clock, nil), clock)
	attached := storage.InventoryHandleRecord{Location: "/runs/a", PublishedAt: bucket.now.Add(-time.Hour), ManifestSHA256: strings.Repeat("a", 64), AttachedAt: bucket.now}
	source.attach = func(ctx context.Context) error {
		now = now.Add(2 * time.Second)
		inventory := extid.Payload{0xee}
		if _, _, err := bucket.store.InsertExternalInventory(ctx, storage.ExternalInventory{
			ID: inventory, StorageID: bucket.id, Location: attached.Location, ImportedAt: bucket.now,
			Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), ListingStartedAt: new(attached.PublishedAt), ListingFinishedAt: attached.PublishedAt, ManifestSHA256: attached.ManifestSHA256},
		}); err != nil {
			return err
		}
		_, err := bucket.store.PutInventoryInUse(ctx, storage.InventoryUse{
			StorageID: bucket.id, InventoryID: inventory, Handle: attached,
			Read: storage.PathRead{StorageID: bucket.id, Source: storage.ObservationSourceInventory, InventoryID: &inventory, Run: attached.ManifestSHA256, BeganAt: bucket.now, EndedAt: bucket.now, Captured: map[string]bool{}},
		}, bucket.now)
		return err
	}

	if _, err := refresher.ObserveFirst(ctx, bucket.id, "runs/", registrationKey(t, bucket.store, bucket.id, "runs/"), true); err != nil {
		t.Fatal(err)
	}
	if want := []observation.Limits{{MaxDuration: 5 * time.Second}, {MaxDuration: 3 * time.Second}}; !reflect.DeepEqual(source.limits, want) {
		t.Fatalf("live read limits = %+v, want %+v", source.limits, want)
	}
}

func TestFirstObservationClaimMatchesHandle(t *testing.T) {
	idA := extid.Payload{1}
	idB := extid.Payload{2}
	manifestA := strings.Repeat("a", 64)
	manifestB := strings.Repeat("b", 64)
	handle := storage.InventoryHandleRecord{
		InventoryID:    &idA,
		Location:       "/listings/a",
		ManifestSHA256: manifestA,
		AttachedAt:     time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}
	sameListing := storage.InventoryHandleRecord{
		InventoryID:    &idA,
		Location:       "/listings/a",
		ManifestSHA256: manifestA,
		ScopePrefix:    "runs/",
		AttachedAt:     time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
	}
	nilID := storage.InventoryHandleRecord{Location: "/listings/a", ManifestSHA256: manifestA}

	for _, test := range []struct {
		name    string
		claim   storage.FirstObservationClaim
		current *storage.InventoryHandleRecord
		want    bool
	}{
		{"neither attached", storage.FirstObservationClaim{}, nil, true},
		{"unattached claim with attached handle", storage.FirstObservationClaim{}, &handle, false},
		{"attached claim with no handle", storage.FirstObservationClaim{Attached: true, Handle: handle}, nil, false},
		{"same listing", storage.FirstObservationClaim{Attached: true, Handle: handle}, &sameListing, true},
		{"both nil inventory ID", storage.FirstObservationClaim{Attached: true, Handle: nilID}, &storage.InventoryHandleRecord{Location: "/listings/a", ManifestSHA256: manifestA}, true},
		{"claimed nil inventory ID vs non-nil", storage.FirstObservationClaim{Attached: true, Handle: nilID}, &handle, false},
		{"claimed non-nil inventory ID vs nil", storage.FirstObservationClaim{Attached: true, Handle: handle}, &nilID, false},
		{"different inventory ID", storage.FirstObservationClaim{Attached: true, Handle: handle}, &storage.InventoryHandleRecord{InventoryID: &idB, Location: "/listings/a", ManifestSHA256: manifestA}, false},
		{"different location", storage.FirstObservationClaim{Attached: true, Handle: handle}, &storage.InventoryHandleRecord{InventoryID: &idA, Location: "/listings/b", ManifestSHA256: manifestA}, false},
		{"different manifest", storage.FirstObservationClaim{Attached: true, Handle: handle}, &storage.InventoryHandleRecord{InventoryID: &idA, Location: "/listings/a", ManifestSHA256: manifestB}, false},
	} {
		if got := test.claim.MatchesHandle(test.current); got != test.want {
			t.Errorf("%s: MatchesHandle = %t, want %t", test.name, got, test.want)
		}
	}
}
