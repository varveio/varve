// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

// TestFirstObservationOfAnAttachedInventoryGivesWayToALaterOne covers
// publications in a row: an observation claimed against one inventory
// writes nothing once another is in use or none is, so an earlier
// inventory's figures never replace a later one's.
func TestFirstObservationOfAnAttachedInventoryGivesWayToALaterOne(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	bucket := selected.gcsTestBucket(t, true)
	id := swathtest.StorageIDOf(t, bucket)
	store, err := sqlite.Open(ctx, selected.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.SetListingHome(string(selected.home))
	for _, path := range []string{"kept/", "superseded/"} {
		if _, err := selected.Register(ctx, bucket.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}

	earlier := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	later := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	swathtest.SetPublishedAt(t, later, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	if err := selected.ImportInUse(ctx, bucket.ID, earlier); err != nil {
		t.Fatal(err)
	}
	superseded := claimFirstObservation(t, store, id, "superseded/")
	if err := selected.ImportInUse(ctx, bucket.ID, later); err != nil {
		t.Fatal(err)
	}
	record := storage.ObservationRecord{
		Source:     storage.ObservationSourceLive,
		Kind:       observation.KindPrefix,
		Coverage:   observation.CoverageFull,
		Stats:      &storage.StatsRecord{Count: 1, SizeBytes: new(int64(100))},
		ObservedAt: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC),
	}

	// An observation claimed against the earlier inventory writes nothing.
	if _, err := store.PublishRegistrationObservation(ctx, id, "superseded/", superseded, record, false); !errors.Is(err, storage.ErrInventoryHandleChanged) {
		t.Fatalf("publication for a superseded inventory = %v", err)
	}
	requireUnobserved(t, store, id, "superseded/")
	current := claimFirstObservation(t, store, id, "superseded/")
	if published, err := store.PublishRegistrationObservation(ctx, id, "superseded/", current, record, false); err != nil || !published {
		t.Fatalf("publication for the inventory in use = (%t, %v)", published, err)
	}

	// Nor does one for a Bucket that has no inventory in use any more.
	kept := claimFirstObservation(t, store, id, "kept/")
	if _, err := selected.UpdateStorage(ctx, bucket.ID, apiv1.StoragePatch{InventoryID: wire.Null[string]()}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishRegistrationObservation(ctx, id, "kept/", kept, record, false); !errors.Is(err, storage.ErrInventoryHandleChanged) {
		t.Fatalf("publication for a Bucket with no inventory in use = %v", err)
	}
	requireUnobserved(t, store, id, "kept/")
}

// claimFirstObservation claims path's first observation and requires the
// claim to name the inventory attached now.
func claimFirstObservation(t *testing.T, store *sqlite.Store, id extid.StorageID, path string) storage.FirstObservationClaim {
	t.Helper()
	claim, err := store.ClaimRegistrationObservation(context.Background(), id, path, 0, false)
	if err != nil || !claim.Attached {
		t.Fatalf("claim %q = (%+v, %v), want one against the attached inventory", path, claim, err)
	}
	return claim
}

// requireUnobserved fails unless path has no observation.
func requireUnobserved(t *testing.T, store *sqlite.Store, id extid.StorageID, path string) {
	t.Helper()
	record, err := store.GetRegisteredPath(context.Background(), id.Owner(), path)
	if err != nil || record.Observation != nil {
		t.Fatalf("%q after a refused publication = (%+v, %v), want it unobserved", path, record.Observation, err)
	}
}

// TestAttachByIDRefreshesOnADetachedServer covers varve serve and varve ui,
// which serve the v1 API: putting an earlier inventory back in use
// keeps the newer root observation.
func TestAttachByIDRefreshesOnADetachedServer(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	bucket := selected.gcsTestBucket(t, true)

	earlier := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	later := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	laterFinished := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	swathtest.SetPublishedAt(t, later, laterFinished.Add(time.Second))
	swathtest.EditManifest(t, later, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["listing_finished_at"] = laterFinished.Format(time.RFC3339)
	})

	first, err := selected.ImportListing(ctx, bucket.ID, swathtest.Import{Location: earlier})
	if err != nil || first.Inventory.Result == nil {
		t.Fatalf("earlier import = (%+v, %v)", first, err)
	}
	root, err := selected.Path(ctx, bucket.ID, "")
	earlierFinished := first.Inventory.Result.ListingFinishedAt.Time
	if err != nil || root.Observation == nil || root.Observation.InventoryID == nil || *root.Observation.InventoryID != first.Inventory.ID || !root.Observation.ObservedAt.Equal(earlierFinished) || !earlierFinished.Before(laterFinished) {
		t.Fatalf("root observation after the earlier import = (%+v, %v), want %s at %s before %s", root.Observation, err, first.Inventory.ID, earlierFinished, laterFinished)
	}

	second, err := selected.ImportListing(ctx, bucket.ID, swathtest.Import{Location: later})
	if err != nil || !second.Inventory.InUse || second.Inventory.Result == nil {
		t.Fatalf("later import = (%+v, %v)", second, err)
	}
	root, err = selected.Path(ctx, bucket.ID, "")
	if err != nil || root.Observation == nil || root.Observation.InventoryID == nil || *root.Observation.InventoryID != second.Inventory.ID || !root.Observation.ObservedAt.Equal(laterFinished) {
		t.Fatalf("root after the later import = (%+v, %v), want it read from %s", root, err, second.Inventory.ID)
	}

	attached, err := selected.UpdateStorage(ctx, bucket.ID, apiv1.StoragePatch{InventoryID: wire.Of(first.Inventory.ID)})
	if err != nil || attached.InventoryID == nil || *attached.InventoryID != first.Inventory.ID {
		t.Fatalf("reattach earlier inventory = (%+v, %v), want %s", attached.InventoryID, err, first.Inventory.ID)
	}
	// Unlike the old client, v1 preserves an observation from a later listing.
	root, err = selected.Path(ctx, bucket.ID, "")
	if err != nil || root.Observation == nil || root.Observation.InventoryID == nil || *root.Observation.InventoryID != second.Inventory.ID || !root.Observation.ObservedAt.Equal(laterFinished) {
		t.Fatalf("root observation after reattachment = (%+v, %v), want %s at %s", root.Observation, err, second.Inventory.ID, laterFinished)
	}
}

// TestARefreshNamingItsInventoryReadsThatOneOrNone covers a client that
// refreshes from the listing it just made: when another inventory came
// into use meanwhile, the refresh is INVENTORY_CONFLICT and publishes
// nothing, never reading the other one; naming the one in use reads it.
func TestARefreshNamingItsInventoryReadsThatOneOrNone(t *testing.T) {
	ctx := context.Background()
	record := openV1Record(t)
	id := record.gcsTestBucket(t, true).ID
	first, err := record.ImportListing(ctx, id, swathtest.Import{Location: swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))})
	if err != nil {
		t.Fatal(err)
	}
	// Another listing comes into use after the first was looked at.
	second, err := record.ImportListing(ctx, id, swathtest.Import{Location: swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))})
	if err != nil || !second.Inventory.InUse {
		t.Fatalf("second import = (%+v, %v)", second, err)
	}
	if _, err := record.Register(ctx, id, apiv1.CreatePathRequest{Path: "a/"}); err != nil {
		t.Fatal(err)
	}
	before, err := record.Path(ctx, id, "a/")
	if err != nil || before.Observation == nil {
		t.Fatalf("root before = (%+v, %v)", before, err)
	}

	from := apiv1.SourceInventory
	_, err = record.Refresh(ctx, id, "a/", apiv1.RefreshRequest{Source: &from, ExpectedInventoryID: &first.Inventory.ID})
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInventoryConflict || portable.Details()["expected_inventory_id"] != first.Inventory.ID {
		t.Fatalf("refresh expecting the earlier inventory = %v, want INVENTORY_CONFLICT", err)
	}
	after, err := record.Path(ctx, id, "a/")
	if err != nil || after.Observation == nil || !after.Observation.ObservedAt.Equal(before.Observation.ObservedAt.Time) {
		t.Fatalf("path after a refused refresh = (%+v, %v), want it unchanged", after, err)
	}

	response, err := record.Refresh(ctx, id, "a/", apiv1.RefreshRequest{Source: &from, ExpectedInventoryID: &second.Inventory.ID})
	if err != nil || response.InventoryID == nil || *response.InventoryID != second.Inventory.ID {
		t.Fatalf("refresh expecting the inventory in use = (%+v, %v)", response, err)
	}

	for _, test := range []struct {
		name    string
		request apiv1.RefreshRequest
		code    apierr.Code
	}{
		{"unparseable", apiv1.RefreshRequest{Source: &from, ExpectedInventoryID: new("inv_x")}, apierr.CodeInvalidRequest},
		{"without from", apiv1.RefreshRequest{ExpectedInventoryID: &second.Inventory.ID}, apierr.CodeInvalidRequest},
	} {
		_, err := record.Refresh(ctx, id, "a/", test.request)
		if !errors.As(err, &portable) || portable.Code() != test.code {
			t.Errorf("%s: %v, want %s", test.name, err, test.code)
		}
	}
}

// TestFilesystemRefreshAdmitsLinksListing checks saved links-tier figures for local and remote Filesystems.
func TestFilesystemRefreshAdmitsLinksListing(t *testing.T) {
	root := t.TempDir()
	listing := swathtest.RefreshableDatasetAt(t, swathtest.LocalEntries, root)
	// The fixture already contains device, allocation and link facts.
	// Label that collection with the tier used by a Windows producer.
	swathtest.EditManifest(t, listing, func(manifest map[string]any) {
		swathtest.Extension(manifest)["collected"].(map[string]any)["metadata"] = "links"
	})

	for _, machine := range []string{"local", "remote"} {
		t.Run(machine, func(t *testing.T) {
			record := openV1Record(t)
			id := swathtest.StorageIDOf(t, record.AddFilesystem(t, root))
			if machine == "remote" {
				db, err := sql.Open("sqlite", record.home.DatabasePath())
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				moveToMachine(t, db, id.Payload, "laptop")
			}
			ctx := t.Context()
			if _, err := record.Register(ctx, id.String(), apiv1.CreatePathRequest{Path: "dir", Refresh: new(false)}); err != nil {
				t.Fatal(err)
			}
			seedGroupInventory(t, record.backend, id, listing)

			refreshPaths(ctx, t, record, id, swathtest.From(storage.EntrySourceInventory), "dir")
			got := observationOf(t, record, id, "dir")
			if got == nil || got.Source != storage.ObservationSourceInventory || got.Stats == nil || got.Stats.Count != 2 || got.Stats.Bytes != 2*4096 {
				t.Fatalf("refreshed dir = %+v, want inventory figures for two files using 8192 bytes", got)
			}
		})
	}
}
