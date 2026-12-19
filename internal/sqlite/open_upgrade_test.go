// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestOpenUpgradesAnOlderRecord opens a version 1 record holding a
// canceled inventory and its tagged folder, by Open and by OpenRead: the
// open upgrades it in place to the latest version, respelling both and
// leaving it in WAL mode, and reports the upgrade, and a second open finds
// nothing to upgrade.
func TestOpenUpgradesAnOlderRecord(t *testing.T) {
	for _, opening := range recordOpens {
		t.Run(opening.name, func(t *testing.T) {
			ctx := context.Background()
			path := seededVersionOneRecord(t)

			store, err := opening.open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if from, to, ok := store.Upgraded(); !ok || from != 1 || to != latestSchemaVersion {
				t.Errorf("Upgraded() = (%d, %d, %t), want (1, %d, true)", from, to, ok, latestSchemaVersion)
			}
			assertPragma(t, store.db, "journal_mode", "wal")
			got := queryLines(t, store.db, "SELECT status FROM inventories UNION ALL SELECT value FROM path_tags")
			if want := []string{"canceled", "canceled"}; !slices.Equal(got, want) {
				t.Errorf("status and tag = %q, want %q", got, want)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			assertSchemaVersion(t, path, latestSchemaVersion)

			store, err = opening.open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, ok := store.Upgraded(); ok {
				t.Error("a second open reported an upgrade")
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestOpenReappliesMigrationTwo opens a record that migration 2 rebuilt
// but whose version table still says 1, as a process that stops between
// the migration's COMMIT and its version row leaves it: the open applies
// the migration again, and the later ones, and leaves the record at the
// latest version with a fresh record's schema and the same rows.
func TestOpenReappliesMigrationTwo(t *testing.T) {
	for _, opening := range recordOpens {
		t.Run(opening.name, func(t *testing.T) {
			ctx := context.Background()
			path := seededVersionOneRecord(t)
			db := rawDatabase(t, path)
			migrateTo(t, db, 2)

			const rows = "SELECT inventory_pk || ' ' || status || ' ' || hex(id) FROM inventories UNION ALL SELECT path || ' ' || key || ' ' || value FROM path_tags"
			before := queryLines(t, db, rows)
			execAll(t, db, "DELETE FROM goose_db_version WHERE version_id = 2")
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			schema := schemaOf(t, freshRecord(t))

			store, err := opening.open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			got := queryLines(t, store.db, rows)
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, before) {
				t.Errorf("rows = %q, want %q", got, before)
			}
			if got := schemaOf(t, path); !slices.Equal(got, schema) {
				t.Errorf("schema =\n%q\nwant\n%q", got, schema)
			}
			assertSchemaVersion(t, path, latestSchemaVersion)
		})
	}
}

// TestConcurrentOpensUpgradeOnce starts eight opens of one version 1
// record at once: the migration lock lets one upgrade it, and every open
// gets the upgraded record.
func TestConcurrentOpensUpgradeOnce(t *testing.T) {
	path := seededVersionOneRecord(t)

	start := make(chan struct{})
	var opened sync.WaitGroup
	var upgrades atomic.Int32
	errs := make(chan error, 8)
	for i := range 8 {
		opened.Go(func() {
			<-start
			store, err := recordOpens[i%len(recordOpens)].open(context.Background(), path)
			if err == nil {
				if _, _, ok := store.Upgraded(); ok {
					upgrades.Add(1)
				}
				err = store.Close()
			}
			errs <- err
		})
	}
	close(start)
	opened.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if got := upgrades.Load(); got != 1 {
		t.Errorf("opens that upgraded = %d, want 1", got)
	}
	assertSchemaVersion(t, path, latestSchemaVersion)
}

// TestOpenReadOnlyRefusesAnOlderRecord checks that a read-only open
// refuses a version 1 record as unavailable, saying how to upgrade it, and
// leaves its files byte-identical, and that OpenExisting, which applies no
// migration, refuses it too.
func TestOpenReadOnlyRefusesAnOlderRecord(t *testing.T) {
	path := seededVersionOneRecord(t)
	before := snapshotFiles(t, []string{path, path + "-wal", path + "-shm", path + "-journal"})

	store, exists, err := OpenReadOnly(context.Background(), path)
	if store != nil {
		store.Close()
	}
	wantUnavailable(t, err, "Run varve status once, or varve serve without --read-only")
	if !exists {
		t.Error("OpenReadOnly reported no record")
	}
	requireFilesUnchanged(t, "read-only refusal", before)

	if store, err := OpenExisting(context.Background(), path); err == nil {
		store.Close()
		t.Error("OpenExisting opened a version 1 record")
	}
	assertSchemaVersion(t, path, 1)
}

// seededVersionOneRecord makes a closed version 1 record holding one
// inventory stored as `cancelled`, whose registered folder is tagged with
// its status.
func seededVersionOneRecord(t *testing.T) string {
	t.Helper()

	path, db := versionOneRecord(t)
	execAll(t, db,
		"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (1, randomblob(12), 'bucket', 'bucket', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z')",
		"INSERT INTO inventories (id, storage_pk, status, ownership, requested_at, attempt, auth_mode) VALUES (randomblob(12), 1, 'cancelled', 'managed', '2026-11-19T12:00:00Z', 1, 'signed')",
		"INSERT INTO paths (storage_pk, path, updated_at, registered_at) VALUES (1, 'folder', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z')",
		"INSERT INTO path_tags (storage_pk, path, key, value) VALUES (1, 'folder', 'varve.inventory_status', 'cancelled')",
		"PRAGMA journal_mode = DELETE",
	)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func wantUnavailable(t *testing.T, err error, message string) {
	t.Helper()

	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || !strings.Contains(err.Error(), message) {
		t.Fatalf("open = %v, want %s containing %q", err, apierr.CodeUnavailable, message)
	}
}

// TestOpenUpgradesAPopulatedSchemaTwoRecord opens a record at schema
// version 2, as release 0.3.0 leaves it: a Filesystem whose imported
// listing of one folder is in use, and registered paths with a
// description, tags, attributes, Varve's own folders, and figures read
// live and from the listing. The open upgrades it to the latest version,
// every row keeps every value it had, and the record reads back the
// paths, their tags, attributes and figures, and the inventory in use.
func TestOpenUpgradesAPopulatedSchemaTwoRecord(t *testing.T) {
	for _, opening := range recordOpens {
		t.Run(opening.name, func(t *testing.T) {
			path, db := versionOneRecord(t)
			migrateTo(t, db, 2)
			const (
				at       = "'2026-12-13T19:20:43.000000000Z'"
				manifest = "'95891e19de409f7709a12624eac958dffecdcc668ee537429457414671bbdbb7'"
			)
			execAll(t, db,
				"INSERT INTO machines (machine_pk, machine_id, name, tags, created_at, updated_at) VALUES (1, X'A10000000000000000000000', 'host', '{}', "+at+", "+at+")",
				"INSERT INTO record_machine (singleton, machine_pk) VALUES (1, 1)",
				"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, declared_locator, current_locator, machine_pk, live_listing, inventory_retention, created_at, updated_at) VALUES (1, X'F10000000000000000000000', 'work', 'filesystem', 'file:///', 'file:///', 1, 1, 'two', "+at+", "+at+")",
				"INSERT INTO inventories (inventory_pk, id, storage_pk, status, scope_prefix, imported_at, ownership, location, snapshot, settled_at, launch_options, resupply, coverage, object_count, total_bytes, allocated_bytes, unmeasured_entries, observed_from, observed_through, manifest_sha256, artifact_state) VALUES (1, X'B10000000000000000000000', 1, 'completed', 'data/proj', "+at+", 'external', '/listings/proj', X'', "+at+", '[]', '[]', 'full', 26, 21384, 126976, 1, "+at+", "+at+", "+manifest+", 'available')",
				"INSERT INTO inventory_handles (storage_pk, location, published_at, manifest_sha256, attached_at, snapshot, refresh_from, filesystem_total_bytes, filesystem_free_bytes, filesystem_available_bytes, filesystem_measured_at) VALUES (1, '/listings/proj', "+at+", "+manifest+", "+at+", X'', 'live', 206900281344, 21813166080, 21796388864, "+at+")",
				"UPDATE storage_resources SET inventory_id = X'B10000000000000000000000'",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at) VALUES (1, 1, '', "+at+", "+at+")",
				"INSERT INTO paths (registration_pk, storage_pk, path, description, updated_at, registered_at, varve_home) VALUES (2, 1, 'home', 'Varve''s record: its database and its inventories.', "+at+", "+at+", 1), (3, 1, 'home/db', NULL, "+at+", "+at+", 0)",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, subtree_last_modified_at, observed_at, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_source) VALUES (4, 1, 'data', "+at+", "+at+", 'directory', 'full', 26, 135168, 21384, "+at+", "+at+", 0, 0, 0, 0, 0, 'live')",
				"INSERT INTO paths (registration_pk, storage_pk, path, description, refresh_generation, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, subtree_last_modified_at, subtree_unmeasured_entries, observed_at, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_inventory_id, observation_source, observation_run) VALUES (9, 1, 'data/proj', 'Imaging project', 2, "+at+", "+at+", 'directory', 'full', 26, 126976, 21384, "+at+", 1, "+at+", 0, 0, 0, 0, 0, X'B10000000000000000000000', 'inventory', "+manifest+")",
				"INSERT INTO paths (registration_pk, storage_pk, path, refresh_generation, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, subtree_last_modified_at, observed_at, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_inventory_id, observation_source, observation_run) VALUES (10, 1, 'data/proj/with space', 2, "+at+", "+at+", 'directory', 'full', 1, 4096, 6, "+at+", "+at+", 0, 0, 0, 0, 0, X'B10000000000000000000000', 'inventory', "+manifest+")",
				"INSERT INTO path_tags (storage_pk, path, key, value) VALUES (1, 'home/db', 'varve.contents', 'database'), (1, 'data/proj', 'team', 'imaging'), (1, 'data/proj', 'stage', 'raw'), (1, 'data/proj/with space', 'odd', 'yes')",
				`INSERT INTO path_attributes (storage_pk, path, key, value_json) VALUES (1, 'data/proj', 'owner', '"alice"'), (1, 'data/proj', 'seed', '7')`,
				"PRAGMA journal_mode = DELETE",
			)
			columns := tableColumns(t, db)
			before := tableRows(t, db, columns)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			store, err := opening.open(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if from, to, ok := store.Upgraded(); !ok || from != 2 || to != latestSchemaVersion {
				t.Fatalf("Upgraded() = (%d, %d, %t), want (2, %d, true)", from, to, ok, latestSchemaVersion)
			}
			if got := tableRows(t, store.db, columns); !reflect.DeepEqual(got, before) {
				t.Errorf("rows after the upgrade =\n%q\nwant\n%q", got, before)
			}

			work := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{0xf1}}}
			registered, err := store.GetRegisteredPath(t.Context(), work.Owner(), "data/proj")
			if err != nil {
				t.Fatal(err)
			}
			observed := registered.Observation
			if registered.Description == nil || *registered.Description != "Imaging project" || registered.Attributes["owner"] != "alice" ||
				registered.RegistrationMethod != storage.RegisteredManually || observed == nil || observed.Stats == nil ||
				observed.Stats.Count != 26 || observed.Stats.SizeBytes == nil || *observed.Stats.SizeBytes != 21384 ||
				observed.InventoryID == nil || *observed.InventoryID != (extid.Payload{0xb1}) {
				t.Errorf("data/proj after the upgrade = %+v, observation %+v", registered, observed)
			}
			tags, err := store.ListTagsForPaths(t.Context(), work.Owner(), []string{"data/proj", "data/proj/with space", "home/db"})
			if err != nil {
				t.Fatal(err)
			}
			if len(tags) != 4 {
				t.Errorf("tags after the upgrade = %+v, want the 4 written", tags)
			}
			inUse, found, err := store.InventoryInUse(t.Context(), work)
			if err != nil || !found || inUse.ID != (extid.Payload{0xb1}) || !inUse.Completed {
				t.Errorf("inventory in use after the upgrade = %+v, %t, %v; want the completed listing", inUse, found, err)
			}
		})
	}
}

// tableColumns lists the columns of each table of db but goose's.
func tableColumns(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()

	columns := map[string][]string{}
	for _, table := range queryLines(t, db, "SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT IN ('"+versionTable+"', 'sqlite_sequence')") {
		columns[table] = queryLines(t, db, "SELECT name FROM pragma_table_info('"+table+"') ORDER BY cid")
	}
	return columns
}

// tableRows lists the rows of each table of columns, each as the quoted
// values of those columns, in key order.
func tableRows(t *testing.T, db *sql.DB, columns map[string][]string) map[string][]string {
	t.Helper()

	rows := map[string][]string{}
	for table, names := range columns {
		values := make([]string, len(names))
		for i, name := range names {
			values[i] = "quote(\"" + name + "\")"
		}
		rows[table] = queryLines(t, db, "SELECT "+strings.Join(values, " || ' ' || ")+" FROM \""+table+"\" ORDER BY rowid")
	}
	return rows
}

// TestOpenReadSaysAnOlderRecordNeedsAWritableUpgrade reads a version 1
// record in a folder no file can be created in: the open refuses it as
// unavailable, saying that an earlier Varve wrote it and that reading it
// needs an upgrade, which needs the folder writable.
func TestOpenReadSaysAnOlderRecordNeedsAWritableUpgrade(t *testing.T) {
	path := seededVersionOneRecord(t)
	denyCreatingFiles(t, filepath.Dir(path))

	store, _, err := OpenRead(t.Context(), path)
	if store != nil {
		store.Close()
	}
	wantUnavailable(t, err, "was written by an earlier Varve, at schema version 1, and this release must upgrade it to read it")
	if !IsRecordFailure(err) {
		t.Errorf("open = %v, want a failure of the record", err)
	}
}
