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

// TestInventoryHandleSpaceIsAllOrNone checks that the schema refuses a
// handle whose filesystem space has only some of its four columns, which
// the handle reader rejects, and accepts all four or none.
func TestInventoryHandleSpaceIsAllOrNone(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	filesystem := testFilesystem(t, store)
	pk, err := getStoragePK(ctx, sqlcgen.New(store.db), filesystem)
	if err != nil {
		t.Fatal(err)
	}

	measuredAt := storedTime(inventoryTestTime)
	var invPK int64
	if err := store.db.QueryRowContext(ctx, `
		INSERT INTO inventories (
			inventory_id,
			storage_pk,
			status,
			imported_at,
			ownership,
			origin,
			location,
			settled_at,
			coverage,
			observed_through,
			manifest_sha256
		) VALUES (X'0102030405060708090a0b0c', ?, 'completed', ?, 'external', 'imported', '/listing', ?, 'full', ?, ?)
		RETURNING inventory_pk
	`, pk, measuredAt, measuredAt, measuredAt, storedDigest(strings.Repeat("a", 64))).Scan(&invPK); err != nil {
		t.Fatal(err)
	}
	insert := func(total, free, available, measured any) error {
		_, err := store.db.ExecContext(ctx, `
			INSERT INTO inventory_handles (
				storage_pk,
				inventory_pk,
				location,
				published_at,
				manifest_sha256,
				attached_at,
				filesystem_total_bytes,
				filesystem_free_bytes,
				filesystem_available_bytes,
				filesystem_measured_at
			) VALUES (?, ?, '/listing', ?, ?, ?, ?, ?, ?, ?)
		`, pk, invPK, measuredAt, storedDigest(strings.Repeat("a", 64)), measuredAt, total, free, available, measured)
		return err
	}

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
			t.Cleanup(func() {
				if _, err := store.db.ExecContext(ctx, "DELETE FROM inventory_handles WHERE storage_pk = ?", pk); err != nil {
					t.Fatal(err)
				}
			})

			err := insert(test.total, test.free, test.available, test.measure)
			if test.accepted {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var failure *sqliteDriver.Error
			if !errors.As(err, &failure) || failure.Code() != sqlite3.SQLITE_CONSTRAINT_CHECK {
				t.Fatalf("insert = %v, want SQLITE_CONSTRAINT_CHECK", err)
			}
		})
	}
}
