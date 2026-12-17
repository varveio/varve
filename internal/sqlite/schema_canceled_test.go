// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	sqlite3 "modernc.org/sqlite/lib"
)

// versionOneStatuses are the inventory statuses a version 1 record stores,
// each with the status migration 2 gives it.
var versionOneStatuses = []struct{ old, current string }{
	{"pending", "pending"},
	{"running", "running"},
	{"cancelling", "canceling"},
	{"interrupted", "interrupted"},
	{"failed", "failed"},
	{"cancelled", "canceled"},
	{"completed", "completed"},
}

// TestMigrationTwoRespellsInventoryStatuses builds a version 1 record with
// an inventory in each status, the importing one canceling and one in use
// by its storage, and two folders tagged with their inventories' status,
// and migrates it: every row keeps its key and other fields, the two
// cancel statuses and their tags take the American spelling while a
// person's tag keeps its value, the old spellings are refused, and the
// schema is a fresh record's.
func TestMigrationTwoRespellsInventoryStatuses(t *testing.T) {
	ctx := context.Background()
	path, db := versionOneRecord(t)

	for i, status := range versionOneStatuses {
		phase := "NULL"
		if status.old == "cancelling" {
			phase = "'importing'"
		}
		execAll(t, db,
			fmt.Sprintf("INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (%d, randomblob(12), 'bucket-%d', 'bucket', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z')", i+1, i+1),
			fmt.Sprintf("INSERT INTO inventories (inventory_pk, id, storage_pk, status, engine_phase, ownership, requested_at, attempt, auth_mode) VALUES (%d, randomblob(12), %d, '%s', %s, 'managed', '2026-11-19T12:00:00Z', 1, 'signed')", 10+i, i+1, status.old, phase),
		)
	}
	execAll(t, db,
		"UPDATE storage_resources SET inventory_id = (SELECT id FROM inventories WHERE status = 'completed') WHERE slug = 'bucket-7'",
		"INSERT INTO paths (storage_pk, path, updated_at, registered_at) VALUES (3, 'folder', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z'), (6, 'folder', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z')",
		"INSERT INTO path_tags (storage_pk, path, key, value) VALUES (3, 'folder', 'varve.inventory_status', 'cancelling'), (6, 'folder', 'varve.inventory_status', 'cancelled'), (6, 'folder', 'team', 'cancelled')",
	)

	before := inventoryRows(t, db)
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}

	var want []string
	for i, row := range before {
		// The status and, without an engine phase, the engine status.
		fields := strings.Fields(row)
		for _, field := range []int{1, 5} {
			if fields[field] == versionOneStatuses[i].old {
				fields[field] = versionOneStatuses[i].current
			}
		}
		want = append(want, strings.Join(fields, " "))
	}
	if got := inventoryRows(t, db); !slices.Equal(got, want) {
		t.Errorf("inventories after migration =\n%q\nwant\n%q", got, want)
	}
	wantTags := []string{
		"3 folder varve.inventory_status 'canceling'",
		"6 folder team 'cancelled'",
		"6 folder varve.inventory_status 'canceled'",
	}
	if got := queryLines(t, db, "SELECT storage_pk || ' ' || path || ' ' || key || ' ' || quote(value) FROM path_tags ORDER BY storage_pk, key"); !slices.Equal(got, wantTags) {
		t.Errorf("tags after migration = %q, want %q", got, wantTags)
	}
	assertPragma(t, db, "foreign_keys", "1")
	var violations int
	if err := db.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		t.Fatal(err)
	}
	if violations != 0 {
		t.Errorf("foreign key violations = %d, want 0", violations)
	}

	for _, write := range []struct {
		name, statement string
		code            int
	}{
		{"old canceled", "UPDATE inventories SET status = 'cancelled' WHERE status = 'canceled'", sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"old canceling", "UPDATE inventories SET status = 'cancelling' WHERE status = 'canceling'", sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"importing canceled", "UPDATE inventories SET engine_phase = 'importing' WHERE status = 'canceled'", sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"second active", "INSERT INTO inventories (id, storage_pk, status, ownership, requested_at, attempt, auth_mode) VALUES (randomblob(12), 3, 'pending', 'managed', '2026-11-19T12:00:00Z', 1, 'signed')", sqlite3.SQLITE_CONSTRAINT_UNIQUE},
	} {
		t.Run(write.name, func(t *testing.T) {
			_, err := db.Exec(write.statement)
			wantAmendmentConstraint(t, err, write.code)
		})
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	assertSchemaVersion(t, path, latestSchemaVersion)
	if got, want := schemaOf(t, path), schemaOf(t, freshRecord(t)); !slices.Equal(got, want) {
		t.Errorf("migrated schema =\n%q\nwant a fresh record's\n%q", got, want)
	}
}

// TestFreshRecordSpellsCanceled checks that a new record stores the seven
// statuses as the contract spells them and refuses the old spellings.
func TestFreshRecordSpellsCanceled(t *testing.T) {
	store := testStore(t)
	for i, status := range versionOneStatuses {
		execAll(t, store.db,
			fmt.Sprintf("INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (%d, randomblob(12), 'bucket-%d', 'bucket', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z')", i+1, i+1),
			fmt.Sprintf("INSERT INTO inventories (id, storage_pk, status, ownership, requested_at, attempt, auth_mode) VALUES (randomblob(12), %d, '%s', 'managed', '2026-11-19T12:00:00Z', 1, 'signed')", i+1, status.current),
		)
	}

	for _, old := range []string{"cancelling", "cancelled"} {
		_, err := store.db.Exec("UPDATE inventories SET status = ? WHERE status = 'failed'", old)
		wantAmendmentConstraint(t, err, sqlite3.SQLITE_CONSTRAINT_CHECK)
	}
}

// versionOneRecord creates a record at schema version 1 and returns its
// path and an open connection to it, with foreign keys on as an open has
// them.
func versionOneRecord(t *testing.T) (string, *sql.DB) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "home", "varve.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db := rawDatabase(t, path)
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(context.Background(), 1); err != nil {
		t.Fatal(err)
	}

	return path, db
}

// migrateTo applies the migrations to db up to version, as a binary of
// that schema version would have.
func migrateTo(t *testing.T, db *sql.DB, version int64) {
	t.Helper()

	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(context.Background(), version); err != nil {
		t.Fatal(err)
	}
}

// inventoryRows lists each inventory as its key, status, fields and the
// storage's reference to it.
func inventoryRows(t *testing.T, db *sql.DB) []string {
	t.Helper()

	return queryLines(t, db, `SELECT
  inventories.inventory_pk || ' ' || inventories.status || ' ' || hex(inventories.id) || ' ' || inventories.storage_pk || ' ' || coalesce(inventories.engine_phase, '-') || ' ' || inventories.engine_status || ' ' || inventories.requested_at || ' ' || inventories.attempt || ' ' || inventories.auth_mode || ' ' || iif(storage_resources.inventory_id IS NULL, '-', hex(storage_resources.inventory_id))
FROM inventories
JOIN storage_resources
  ON storage_resources.storage_pk = inventories.storage_pk
ORDER BY inventories.inventory_pk`)
}

// queryLines returns the one text column of each row of query.
func queryLines(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()

	rows, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}
