// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	sqliteDriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestInventoryAmendmentChecks(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	queries := sqlcgen.New(store.db)
	pk, err := getStoragePK(ctx, queries, bucket)
	if err != nil {
		t.Fatal(err)
	}

	// A pending managed inventory can have a location before it has a result.
	id := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	_, err = store.db.ExecContext(ctx, `
		INSERT INTO inventories (id, storage_pk, status, ownership, location, requested_at, attempt, auth_mode)
		VALUES (?, ?, 'pending', 'managed', '/record/inventory', ?, 1, 'signed')
	`, id, pk, formatTime(inventoryTestTime))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		set  string
	}{
		{"status", "status = 'starting'"},
		{"engine phase", "engine_phase = 'importing'"},
		{"progress allocation", "progress_allocated_bytes = -1"},
		{"result allocation", "allocated_bytes = -1"},
		{"listing error", "listing_error = 'invalid JSON'"},
		{"use error", "use_error_details = '42'"},
		{"progress phase without a report", "progress_phase = 'listing'"},
		{"progress report without a count", "progress_as_of = requested_at"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := store.db.ExecContext(ctx, "UPDATE inventories SET "+test.set+" WHERE id = ?", id)
			wantAmendmentConstraint(t, err, sqlite3.SQLITE_CONSTRAINT_CHECK)
		})
	}

	_, err = store.db.ExecContext(ctx, `
		UPDATE paths
		SET kind = 'absent',
		    coverage = 'full',
		    observed_at = ?,
		    permission_denied_count = 0,
		    nested_mount_count = 0,
		    symlink_count = 0,
		    over_budget_count = 0,
		    io_error_count = 0,
		    observation_source = 'inventory',
		    observation_run = ?,
		    observation_inventory_id = X'01'
		WHERE storage_pk = ?
	`, formatTime(inventoryTestTime), strings.Repeat("a", 64), pk)
	wantAmendmentConstraint(t, err, sqlite3.SQLITE_CONSTRAINT_CHECK)
}

func TestInventoryDeletionPreservesObservationProvenance(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	handle := testImportHandle("/external/listing")
	id := insertTestImport(t, store, bucket, 1, handle.Location)
	useTestInventory(t, store, bucket, id, handle)

	queries := sqlcgen.New(store.db)
	pk, err := getStoragePK(ctx, queries, bucket)
	if err != nil {
		t.Fatal(err)
	}
	if err := queries.DeleteInventoryRow(ctx, id[:]); err == nil {
		t.Fatal("deleted the inventory in use")
	} else {
		wantAmendmentConstraint(t, err, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY)
	}

	_, err = queries.PublishFirstObservation(ctx, sqlcgen.PublishFirstObservationParams{
		StoragePk: pk, Kind: "absent", Coverage: "full", ObservedAt: formatTime(inventoryTestTime),
		PermissionDeniedCount: 0, NestedMountCount: 0, SymlinkCount: 0, OverBudgetCount: 0, IoErrorCount: 0,
		ObservationSource: "inventory", ObservationInventoryID: id[:], ObservationRun: handle.ManifestSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := queries.SetStorageInventory(ctx, sqlcgen.SetStorageInventoryParams{StoragePk: pk}); err != nil {
		t.Fatal(err)
	}
	if err := queries.DeleteInventoryRow(ctx, id[:]); err != nil {
		t.Fatalf("delete after clearing selection = %v", err)
	}

	record, err := store.GetRegisteredPath(ctx, bucket.Owner(), "")
	if err != nil {
		t.Fatal(err)
	}
	got := record.Observation
	if got == nil || got.InventoryID == nil || *got.InventoryID != id {
		t.Fatalf("observation after deleting the inventory = %+v, want inventory %s", got, id)
	}
}

func wantAmendmentConstraint(t *testing.T, err error, code int) {
	t.Helper()
	var failure *sqliteDriver.Error
	if !errors.As(err, &failure) || failure.Code() != code {
		t.Fatalf("write returned %v, want SQLite constraint code %d", err, code)
	}
}
