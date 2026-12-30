// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestManagedReportPersistenceAndFreshnessGuard(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	store.SetListingHome(t.TempDir())
	bucket := testInventoryBucket(t, store, 1)

	// 1. Insert pending pinned managed report and verify fields round-trip.
	reqKey := storage.ReportRequestKey("s3-inventory", "s3://inv/m.json", map[string]string{"s3_region": "us-east-1"})
	reportID := extid.Payload{0xb1, 1}
	pending, created, err := store.InsertPendingInventory(ctx, storage.PendingInventory{
		ID:               reportID,
		StorageID:        bucket,
		RequestedAt:      inventoryTestTime,
		ReportFormat:     "s3-inventory",
		ReportRequestKey: reqKey,
	})
	if err != nil || !created {
		t.Fatalf("InsertPendingInventory = (%t, %v)", created, err)
	}
	if pending.ReportFormat != "s3-inventory" || pending.ReportRequestKey != reqKey {
		t.Fatalf("pending = %+v, want report_format and report_request_key", pending)
	}
	active, found, err := store.ActiveInventory(ctx, bucket)
	if err != nil || !found || active.ReportFormat != "s3-inventory" || active.ReportRequestKey != reqKey {
		t.Fatalf("ActiveInventory = (%+v, %t, %v)", active, found, err)
	}

	// 2. Settle as completed with report_format and name_only storage_match, putting it in use.
	manifest1 := strings.Repeat("1", 64)
	reportedAt := inventoryTestTime.Add(-72 * time.Hour)
	fileCount := int64(10)
	sizeBytes := int64(500)
	handle1 := storage.InventoryHandleRecord{
		InventoryID:    &reportID,
		Location:       storage.ManagedListingLocation(bucket, reportID),
		PublishedAt:    reportedAt,
		ManifestSHA256: manifest1,
		Managed:        true,
	}
	use1 := testInventoryUse(bucket, reportID, handle1)
	settleTestListing(t, store, storage.ListingSettlement{
		ID:           reportID,
		StorageID:    bucket,
		Attempt:      1,
		Status:       storage.InventoryCompleted,
		FinishedAt:   inventoryTestTime,
		StorageMatch: storage.InventoryMatchedByName,
		Result: &storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         &fileCount,
			SizeBytes:         &sizeBytes,
			ListingStartedAt:  &reportedAt,
			ListingFinishedAt: reportedAt,
			ReportFormat:      "s3-inventory",
			ManifestSHA256:    manifest1,
		},
		Use: &use1,
		By:  storage.SettledByWrite,
	})

	settled, err := store.GetInventoryRecord(ctx, reportID)
	if err != nil {
		t.Fatalf("GetInventoryRecord: %v", err)
	}
	if !settled.InUse || settled.StorageMatch != storage.InventoryMatchedByName || settled.ReportFormat != "s3-inventory" || settled.ReportRequestKey != "" {
		t.Fatalf("settled report = %+v", settled)
	}
	if settled.Result == nil || !settled.Result.FromReport() || settled.Result.ReportFormat != "s3-inventory" {
		t.Fatalf("settled result = %+v", settled.Result)
	}

	// 3. Complete a fresher live listing and put it in use (now at inventoryTestTime).
	liveID := insertTestInventory(t, store, bucket, 2)
	manifest2 := strings.Repeat("2", 64)
	liveFinished := inventoryTestTime
	handle2 := storage.InventoryHandleRecord{
		InventoryID:    &liveID,
		Location:       storage.ManagedListingLocation(bucket, liveID),
		PublishedAt:    liveFinished,
		ManifestSHA256: manifest2,
		Managed:        true,
	}
	use2 := testInventoryUse(bucket, liveID, handle2)
	settleTestListing(t, store, storage.ListingSettlement{
		ID:         liveID,
		StorageID:  bucket,
		Attempt:    1,
		Status:     storage.InventoryCompleted,
		FinishedAt: liveFinished,
		Result: &storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         &fileCount,
			SizeBytes:         &sizeBytes,
			ListingStartedAt:  &liveFinished,
			ListingFinishedAt: liveFinished,
			ManifestSHA256:    manifest2,
		},
		Use: &use2,
		By:  storage.SettledByWrite,
	})

	// 4. Settle a managed report dated 12h after liveFinished: because of the
	// 48h report lag, its current_through (liveFinished - 36h) is OLDER than
	// liveFinished, so it MUST NOT displace the fresher live inventory!
	laggedID := extid.Payload{0xb1, 3}
	if _, created, err := store.InsertPendingInventory(ctx, storage.PendingInventory{
		ID:           laggedID,
		StorageID:    bucket,
		RequestedAt:  liveFinished.Add(12 * time.Hour),
		ReportFormat: "s3-inventory",
	}); err != nil || !created {
		t.Fatalf("InsertPendingInventory lagged = (%t, %v)", created, err)
	}
	manifest3 := strings.Repeat("3", 64)
	laggedReportAt := liveFinished.Add(12 * time.Hour)
	handle3 := storage.InventoryHandleRecord{
		InventoryID:    &laggedID,
		Location:       storage.ManagedListingLocation(bucket, laggedID),
		PublishedAt:    laggedReportAt,
		ManifestSHA256: manifest3,
		Managed:        true,
	}
	use3 := testInventoryUse(bucket, laggedID, handle3)
	settleTestListing(t, store, storage.ListingSettlement{
		ID:         laggedID,
		StorageID:  bucket,
		Attempt:    1,
		Status:     storage.InventoryCompleted,
		FinishedAt: laggedReportAt,
		Result: &storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         &fileCount,
			SizeBytes:         &sizeBytes,
			ListingStartedAt:  &laggedReportAt,
			ListingFinishedAt: laggedReportAt,
			ReportFormat:      "s3-inventory",
			ManifestSHA256:    manifest3,
		},
		Use: &use3,
		By:  storage.SettledByWrite,
	})

	inUse, found, err := store.InventoryInUse(ctx, bucket)
	if err != nil || !found {
		t.Fatalf("InventoryInUse = (%+v, %t, %v)", inUse, found, err)
	}
	if inUse.ID != liveID {
		t.Fatalf("managed report displaced fresher live inventory: in use = %x, want live %x", inUse.ID, liveID)
	}
	laggedRow, err := store.GetInventoryRecord(ctx, laggedID)
	if err != nil {
		t.Fatalf("GetInventoryRecord lagged: %v", err)
	}
	if laggedRow.InUse || laggedRow.UseError != nil {
		t.Fatalf("lagged report = (in_use=%t, use_error=%+v), want false and nil", laggedRow.InUse, laggedRow.UseError)
	}

	// 5. Tightened CHECK constraint refuses a report_request_key that is no digest
	// and refuses retaining report_request_key on settled rows.
	if _, _, err := store.InsertPendingInventory(ctx, storage.PendingInventory{
		ID:               extid.Payload{0xb1, 4},
		StorageID:        bucket,
		RequestedAt:      inventoryTestTime,
		ReportFormat:     "s3-inventory",
		ReportRequestKey: strings.Repeat("z", 64),
	}); err == nil {
		t.Fatal("expected a report_request_key that is no digest to violate CHECK constraint")
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE inventories SET report_request_key = ? WHERE inventory_id = ?`, storedDigest(strings.Repeat("a", 64)), reportID[:]); err == nil {
		t.Fatal("expected non-NULL report_request_key on settled row to violate CHECK constraint")
	}
}
