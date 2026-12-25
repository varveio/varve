// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"reflect"
	"slices"
	"testing"

	sqlite3 "modernc.org/sqlite/lib"
)

const (
	digestA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	digestB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// TestMigrationSevenAdmitsClientListings migrates a populated version 6
// record. Every row keeps every value it had, and the new columns say who
// made each listing and that the server reads each Bucket. The schema is a
// fresh record's. A commit key is then unique in its storage alone.
func TestMigrationSevenAdmitsClientListings(t *testing.T) {
	path, db := populatedVersionSixRecord(t)
	columns := tableColumns(t, db)
	before := tableRows(t, db, columns)

	migrateTo(t, db, 7)
	if got := tableRows(t, db, columns); !reflect.DeepEqual(got, before) {
		t.Errorf("rows after migration =\n%q\nwant\n%q", got, before)
	}
	if err := migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	wantCommits := []string{
		"10 server - - -",
		"11 imported - " + digestB + " -",
	}
	if got := queryLines(t, db, "SELECT inventory_pk || ' ' || origin || ' ' || coalesce(commit_key, '-') || ' ' || coalesce(committed_manifest_sha256, '-') || ' ' || coalesce(imported_from, '-') FROM inventories ORDER BY inventory_pk"); !slices.Equal(got, wantCommits) {
		t.Errorf("commits after migration =\n%q\nwant\n%q", got, wantCommits)
	}
	if got := queryLines(t, db, "SELECT reader FROM bucket_bindings ORDER BY storage_pk"); !slices.Equal(got, []string{"server", "server"}) {
		t.Errorf("readers after migration = %q, want the server for each", got)
	}
	if got := queryLines(t, db, `SELECT "table" FROM pragma_foreign_key_check`); len(got) != 0 {
		t.Errorf("foreign key violations in %q", got)
	}
	assertPragma(t, db, "foreign_keys", "1")

	// received records a received inventory with the manifest digest A.
	// importedFrom and location are SQL literals.
	received := func(storage, origin, key, importedFrom, location string) string {
		return "INSERT INTO inventories (id, storage_pk, status, ownership, origin, commit_key, committed_manifest_sha256, imported_from, imported_at, location, manifest_sha256, coverage, observed_through) VALUES (randomblob(12), " + storage + ", 'completed', 'received', '" + origin + "', '" + key + "', '" + digestA + "', " + importedFrom + ", '2026-12-01T12:00:00Z', " + location + ", '" + digestA + "', 'full', '2026-12-01T12:00:00Z')"
	}
	execAll(t, db,
		received("1", "client", digestA, "NULL", "NULL"),
		received("1", "imported", digestB, "'/archive/a'", "NULL"),
		received("2", "client", digestA, "NULL", "NULL"),
		"UPDATE bucket_bindings SET reader = 'client' WHERE storage_pk = 2",
	)
	for _, write := range []struct {
		name, statement string
		code            int
	}{
		{"commit key twice", received("1", "client", digestA, "NULL", "NULL"), sqlite3.SQLITE_CONSTRAINT_UNIQUE},
		{"received with a location", received("2", "client", digestB, "NULL", "'/listings/b'"), sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"external without a location", "UPDATE inventories SET location = NULL WHERE ownership = 'external'", sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"client's imported from", received("2", "client", digestB, "'/archive/a'", "NULL"), sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"another origin", received("2", "machine", digestB, "NULL", "NULL"), sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"another ownership", "UPDATE inventories SET ownership = 'sent' WHERE ownership = 'received'", sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"another reader", "UPDATE bucket_bindings SET reader = 'machine' WHERE storage_pk = 1", sqlite3.SQLITE_CONSTRAINT_CHECK},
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

// TestOpenReappliesMigrationSeven opens a record that migration 7 changed
// but whose version table still says 6. A process that stops between the
// migration's COMMIT and its version row leaves one so.
func TestOpenReappliesMigrationSeven(t *testing.T) {
	path, db := populatedVersionSixRecord(t)
	migrateTo(t, db, 7)
	columns := tableColumns(t, db)
	before := tableRows(t, db, columns)
	execAll(t, db, "DELETE FROM goose_db_version WHERE version_id = 7")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	got := tableRows(t, store.db, columns)
	// Migration 8 gives each Bucket's settings their present form.
	before["bucket_bindings"] = []string{
		`1 's3' 'aws' 'archive' 1 '{"options":{"region":"us-east-1","path_style":"false"}}' 'server'`,
		`2 'gcs' 'gcs' 'open' NULL '{"anonymous":true}' 'server'`,
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, before) {
		t.Errorf("rows =\n%q\nwant\n%q", got, before)
	}
	if got, want := schemaOf(t, path), schemaOf(t, freshRecord(t)); !slices.Equal(got, want) {
		t.Errorf("schema =\n%q\nwant a fresh record's\n%q", got, want)
	}
	assertSchemaVersion(t, path, latestSchemaVersion)
}

// populatedVersionSixRecord creates a version 6 record with a Bucket of a
// cloud account and a public one. The first has a managed inventory in use
// and an external one.
func populatedVersionSixRecord(t *testing.T) (string, *sql.DB) {
	t.Helper()

	path, db := versionOneRecord(t)
	migrateTo(t, db, 6)
	execAll(t, db,
		"INSERT INTO cloud_accounts (cloud_account_pk, cloud_account_id, slug, name, provider, tags, settings, created_at, updated_at) VALUES (1, randomblob(12), 'lab', 'Lab', 'aws', '{}', '{}', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z')",
		"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (1, randomblob(12), 'archive', 'bucket', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z'), (2, randomblob(12), 'open', 'bucket', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z')",
		`INSERT INTO bucket_bindings (storage_pk, provider, namespace, bucket_name, cloud_account_pk, settings) VALUES (1, 's3', 'aws', 'archive', 1, '{"region":"us-east-1","use_path_style":false}'), (2, 'gcs', 'gcs', 'open', NULL, '{"anonymous":true}')`,
		"INSERT INTO paths (storage_pk, path, updated_at, registered_at) VALUES (1, '', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z'), (2, '', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z'), (1, 'logs/', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z')",
		"INSERT INTO inventories (inventory_pk, id, storage_pk, status, ownership, requested_at, attempt, auth_mode, coverage, observed_through, manifest_sha256) VALUES (10, randomblob(12), 1, 'completed', 'managed', '2026-11-19T12:00:00Z', 1, 'signed', 'full', '2026-11-19T12:30:00Z', '"+digestA+"')",
		"INSERT INTO inventories (inventory_pk, id, storage_pk, status, ownership, imported_at, location, snapshot, storage_match, manifest_sha256, coverage, observed_through) VALUES (11, randomblob(12), 1, 'completed', 'external', '2026-11-20T12:00:00Z', '/listings/a', X'7B7D', 'name_only', '"+digestB+"', 'truncated', '2026-11-20T11:00:00Z')",
		"UPDATE storage_resources SET inventory_id = (SELECT id FROM inventories WHERE inventory_pk = 10) WHERE storage_pk = 1",
	)
	return path, db
}
