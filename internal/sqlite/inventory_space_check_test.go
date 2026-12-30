// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/storage"
	sqliteDriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// TestInventorySpaceIsAllOrNone checks that the schema refuses an inventory
// whose filesystem space has only some of its four columns, which the handle
// reader rejects, and accepts all four or none.
func TestInventorySpaceIsAllOrNone(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	filesystem := testFilesystem(t, store)
	id := settleTestInventory(t, store, filesystem, insertTestInventory(t, store, filesystem, 1), storage.InventoryCompleted)

	measuredAt := storedTime(inventoryTestTime)
	for _, test := range []struct {
		name                            string
		total, free, available, measure any
		accepted                        bool
	}{
		{"total only", 100, nil, nil, nil, false},
		{"free only", nil, 1, nil, nil, false},
		{"available only", nil, nil, 1, nil, false},
		{"measurement only", nil, nil, nil, measuredAt, false},
		{"no measurement", 100, 50, 40, nil, false},
		{"no total", nil, 50, 40, measuredAt, false},
		{"all four", 100, 50, 40, measuredAt, true},
		{"none", nil, nil, nil, nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := store.db.ExecContext(ctx, `
				UPDATE inventories
				SET
					filesystem_total_bytes = ?,
					filesystem_free_bytes = ?,
					filesystem_available_bytes = ?,
					filesystem_measured_at = ?
				WHERE inventory_id = ?
			`, test.total, test.free, test.available, test.measure, id[:])
			if test.accepted {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var failure *sqliteDriver.Error
			if !errors.As(err, &failure) || failure.Code() != sqlite3.SQLITE_CONSTRAINT_CHECK {
				t.Fatalf("update = %v, want SQLITE_CONSTRAINT_CHECK", err)
			}
		})
	}
}
