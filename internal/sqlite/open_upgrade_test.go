// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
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
			// The message alone does not say which file or call failed.
			t.Errorf("%v (cause: %v)", err, errors.Unwrap(err))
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

// tableColumns lists every column of each table of db but goose's,
// generated ones included.
func tableColumns(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()

	columns := map[string][]string{}
	for _, table := range queryLines(t, db, "SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT IN ('"+versionTable+"', 'sqlite_sequence')") {
		columns[table] = queryLines(t, db, "SELECT name FROM pragma_table_xinfo('"+table+"') ORDER BY cid")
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

// TestOpenUpgradesSchemaNineBackfillsObservedFrom opens a version 9 record
// holding live, inventory, store-report, and unobserved paths: upgrading to
// version 10 backfills observed_from = observed_at on non-report observed rows,
// observed_from = observed_at - 48h (current_through) on report rows, and
// leaves unobserved rows with observed_from IS NULL.
func TestOpenUpgradesSchemaNineBackfillsObservedFrom(t *testing.T) {
	for _, opening := range recordOpens {
		t.Run(opening.name, func(t *testing.T) {
			path, db := versionOneRecord(t)
			migrateTo(t, db, 9)
			const (
				regAt             = "2026-12-20T09:00:00.000000000Z"
				liveAt            = "2026-12-20T10:00:00.123456000Z"
				invAt             = "2026-12-20T11:00:00.654321000Z"
				reportAt          = "2026-12-22T12:00:00.250000000Z"
				reportThroughAt   = "2026-12-20T12:00:00.250000000Z"
				reportFracAt      = "2026-03-01T00:00:00.999600000Z"
				reportFracThrough = "2026-02-27T00:00:00.999600000Z"
				reportLeapAt      = "2028-03-01T00:00:00.000000000Z"
				reportLeapThrough = "2028-02-28T00:00:00.000000000Z"
				manifest          = "95891e19de409f7709a12624eac958dffecdcc668ee537429457414671bbdbb7"
			)
			execAll(t, db,
				"INSERT INTO machines (machine_pk, machine_id, name, tags, created_at, updated_at) VALUES (1, X'A10000000000000000000000', 'host', '{}', '"+regAt+"', '"+regAt+"')",
				"INSERT INTO record_machine (singleton, machine_pk) VALUES (1, 1)",
				"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, declared_locator, current_locator, machine_pk, live_listing, inventory_retention, created_at, updated_at) VALUES (1, X'F10000000000000000000000', 'work', 'filesystem', 'file:///', 'file:///', 1, 1, 'two', '"+regAt+"', '"+regAt+"')",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at) VALUES (1, 1, '', '"+regAt+"', '"+regAt+"')",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at) VALUES (2, 1, 'unobserved', '"+regAt+"', '"+regAt+"')",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, observed_at, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_source) VALUES (3, 1, 'live', '"+regAt+"', '"+regAt+"', 'directory', 'full', 4, 16384, 1024, '"+liveAt+"', 0, 0, 0, 0, 0, 'live')",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, observed_at, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_inventory_id, observation_source, observation_run) VALUES (4, 1, 'inv', '"+regAt+"', '"+regAt+"', 'directory', 'full', 8, 32768, 2048, '"+invAt+"', 0, 0, 0, 0, 0, X'B10000000000000000000000', 'inventory', '"+manifest+"')",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, observed_at, observation_from_report, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_inventory_id, observation_source, observation_run) VALUES (5, 1, 'report', '"+regAt+"', '"+regAt+"', 'directory', 'full', 2, 8192, 512, '"+reportAt+"', 1, 0, 0, 0, 0, 0, X'B20000000000000000000000', 'inventory', '"+manifest+"')",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, observed_at, observation_from_report, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_inventory_id, observation_source, observation_run) VALUES (6, 1, 'report-frac', '"+regAt+"', '"+regAt+"', 'directory', 'full', 2, 8192, 512, '"+reportFracAt+"', 1, 0, 0, 0, 0, 0, X'B20000000000000000000000', 'inventory', '"+manifest+"')",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, observed_at, observation_from_report, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_inventory_id, observation_source, observation_run) VALUES (7, 1, 'report-leap', '"+regAt+"', '"+regAt+"', 'directory', 'full', 2, 8192, 512, '"+reportLeapAt+"', 1, 0, 0, 0, 0, 0, X'B20000000000000000000000', 'inventory', '"+manifest+"')",
			)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			store, err := opening.open(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if from, to, ok := store.Upgraded(); !ok || from != 9 || to != latestSchemaVersion {
				t.Fatalf("Upgraded() = (%d, %d, %t), want (9, %d, true)", from, to, ok, latestSchemaVersion)
			}

			work := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{0xf1}}}
			wantLive := time.Date(2026, 12, 20, 10, 0, 0, 123456000, time.UTC)
			wantInv := time.Date(2026, 12, 20, 11, 0, 0, 654321000, time.UTC)
			wantReportFrom := time.Date(2026, 12, 20, 12, 0, 0, 250000000, time.UTC)
			wantReportFracFrom := time.Date(2026, 2, 27, 0, 0, 0, 999600000, time.UTC)
			wantReportLeapFrom := time.Date(2028, 2, 28, 0, 0, 0, 0, time.UTC)

			for _, tc := range []struct {
				path         string
				wantObserved bool
				wantFrom     time.Time
				wantRawFrom  sql.NullString
			}{
				{path: "", wantObserved: false},
				{path: "unobserved", wantObserved: false},
				{path: "live", wantObserved: true, wantFrom: wantLive, wantRawFrom: sql.NullString{String: liveAt, Valid: true}},
				{path: "inv", wantObserved: true, wantFrom: wantInv, wantRawFrom: sql.NullString{String: invAt, Valid: true}},
				{path: "report", wantObserved: true, wantFrom: wantReportFrom, wantRawFrom: sql.NullString{String: reportThroughAt, Valid: true}},
				{path: "report-frac", wantObserved: true, wantFrom: wantReportFracFrom, wantRawFrom: sql.NullString{String: reportFracThrough, Valid: true}},
				{path: "report-leap", wantObserved: true, wantFrom: wantReportLeapFrom, wantRawFrom: sql.NullString{String: reportLeapThrough, Valid: true}},
			} {
				var rawFrom sql.NullString
				if err := store.db.QueryRowContext(t.Context(), "SELECT observed_from FROM paths WHERE path = ?", tc.path).Scan(&rawFrom); err != nil {
					t.Fatalf("SELECT observed_from for %q: %v", tc.path, err)
				}
				if rawFrom != tc.wantRawFrom {
					t.Errorf("%q raw observed_from = %+v, want %+v", tc.path, rawFrom, tc.wantRawFrom)
				}
				got, err := store.GetRegisteredPath(t.Context(), work.Owner(), tc.path)
				if err != nil {
					t.Fatalf("GetRegisteredPath(%q): %v", tc.path, err)
				}
				if !tc.wantObserved {
					if got.Observation != nil {
						t.Errorf("%q observation = %+v, want nil", tc.path, got.Observation)
					}
					continue
				}
				if got.Observation == nil || got.Observation.ObservedFrom == nil || !got.Observation.ObservedFrom.Equal(tc.wantFrom) {
					t.Errorf("%q ObservedFrom = %v, want %v", tc.path, got.Observation, tc.wantFrom)
				}
			}

			under, err := store.RegisteredPathsUnder(t.Context(), work, "")
			if err != nil {
				t.Fatal(err)
			}
			byPath := make(map[string]storage.RegisteredPathState, len(under))
			for _, state := range under {
				byPath[state.Path] = state
			}
			if got := byPath["live"]; got.ObservedFrom == nil || !got.ObservedFrom.Equal(wantLive) || got.Kind != observation.KindDirectory || got.Source != storage.ObservationSourceLive || got.FromReport {
				t.Errorf("RegisteredPathsUnder(live) = %+v, want ObservedFrom=%v, Kind=directory, Source=live, FromReport=false", got, wantLive)
			}
			if got := byPath["inv"]; got.ObservedFrom == nil || !got.ObservedFrom.Equal(wantInv) || got.Kind != observation.KindDirectory || got.Source != storage.ObservationSourceInventory || got.FromReport {
				t.Errorf("RegisteredPathsUnder(inv) = %+v, want ObservedFrom=%v, Kind=directory, Source=inventory, FromReport=false", got, wantInv)
			}
			if got := byPath["report"]; got.ObservedFrom == nil || !got.ObservedFrom.Equal(wantReportFrom) || got.Kind != observation.KindDirectory || got.Source != storage.ObservationSourceInventory || !got.FromReport {
				t.Errorf("RegisteredPathsUnder(report) = %+v, want ObservedFrom=%v, Kind=directory, Source=inventory, FromReport=true", got, wantReportFrom)
			}
			if got := byPath["unobserved"]; got.ObservedFrom != nil || got.ObservedAt != nil || got.Kind != "" || got.Source != "" || got.FromReport {
				t.Errorf("RegisteredPathsUnder(unobserved) = %+v, want empty observation state", got)
			}
		})
	}
}

// TestObservedFromRoundTripAndChooseRegistrationClearsIt verifies that a fresh
// version 10 record round-trips both dated ObservedFrom and nil ObservedFrom
// through every read path (single row, batch children, paged query, refresh
// targets) and first-observation settlement, and that promoting an automatic
// registration to manual (ChooseRegistration) clears observed_from to NULL.
func TestObservedFromRoundTripAndChooseRegistrationClearsIt(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 9)

	regAt := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	startAt := time.Date(2026, 12, 20, 9, 0, 0, 123456000, time.UTC)
	endAt := time.Date(2026, 12, 20, 9, 5, 0, 654321000, time.UTC)
	laterAt := time.Date(2026, 12, 20, 9, 10, 0, 0, time.UTC)
	invID := extid.Payload{0xc1}
	run := strings.Repeat("a", 64)

	for _, p := range []string{"dated/", "undated/", "first/"} {
		registerTestPath(t, store, bucket, p, storage.RegisterPathInput{}, regAt)
	}

	// Publish dated observation via PublishPathRefresh.
	datedSize := int64(42)
	if _, err := store.PublishPathRefresh(ctx, bucket, storage.PathRead{
		StorageID: bucket,
		Path:      "dated/",
		Source:    storage.ObservationSourceLive,
		BeganAt:   startAt,
		EndedAt:   endAt,
		Captured:  map[string]bool{"dated/": true},
		Found: map[string]storage.ObservationRecord{
			"dated/": {
				Kind:     observation.KindPrefix,
				Coverage: observation.CoverageFull,
				Stats:    &storage.StatsRecord{Count: 1, Bytes: datedSize, SizeBytes: &datedSize},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Publish undated inventory observation (ObservedFrom == nil) via writePathRefresh.
	undatedSize := int64(99)
	if _, err := store.PublishPathRefresh(ctx, bucket, storage.PathRead{
		StorageID: bucket,
		Path:      "undated/",
		Source:    storage.ObservationSourceLive,
		EndedAt:   endAt,
		Captured:  map[string]bool{"undated/": true},
		Found: map[string]storage.ObservationRecord{
			"undated/": {
				Kind:     observation.KindPrefix,
				Coverage: observation.CoverageFull,
				Stats:    &storage.StatsRecord{Count: 2, Bytes: undatedSize, SizeBytes: &undatedSize},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Check single-row read, batch children read, paged query read, and RegisteredPathsUnder.
	checkObs := func(label string, path string, obs *storage.ObservationRecord, wantFrom *time.Time) {
		t.Helper()
		if obs == nil {
			t.Fatalf("%s (%q): observation is nil", label, path)
		}
		if wantFrom == nil {
			if obs.ObservedFrom != nil {
				t.Errorf("%s (%q): ObservedFrom = %v, want nil", label, path, *obs.ObservedFrom)
			}
			return
		}
		if obs.ObservedFrom == nil || !obs.ObservedFrom.Equal(*wantFrom) {
			t.Errorf("%s (%q): ObservedFrom = %v, want %v", label, path, obs.ObservedFrom, *wantFrom)
		}
	}

	datedRow, err := store.GetRegisteredPath(ctx, bucket.Owner(), "dated/")
	if err != nil {
		t.Fatal(err)
	}
	checkObs("GetRegisteredPath", "dated/", datedRow.Observation, &startAt)

	undatedRow, err := store.GetRegisteredPath(ctx, bucket.Owner(), "undated/")
	if err != nil {
		t.Fatal(err)
	}
	checkObs("GetRegisteredPath", "undated/", undatedRow.Observation, nil)

	var undatedRaw sql.NullString
	if err := store.db.QueryRowContext(ctx, "SELECT observed_from FROM paths WHERE path = 'undated/'").Scan(&undatedRaw); err != nil {
		t.Fatal(err)
	}
	if undatedRaw.Valid {
		t.Errorf("raw observed_from for undated/ = %q, want NULL", undatedRaw.String)
	}

	children, err := store.ListRegistrationsForPaths(ctx, bucket, []string{"dated/", "undated/"})
	if err != nil {
		t.Fatal(err)
	}
	if len(children) != 2 {
		t.Fatalf("ListRegistrationsForPaths returned %d rows, want 2", len(children))
	}
	checkObs("ListRegistrationsForPaths", children[0].Path, children[0].Observation, &startAt)
	checkObs("ListRegistrationsForPaths", children[1].Path, children[1].Observation, nil)

	page, err := store.QueryPaths(ctx, storage.PathQuery{Limit: 10, Summary: true, GroupKeys: []string{"team"}})
	if err != nil {
		t.Fatal(err)
	}
	byPage := make(map[string]storage.PathRecord, len(page.Records))
	for _, rec := range page.Records {
		byPage[rec.Path] = rec
	}
	checkObs("QueryPaths", "dated/", byPage["dated/"].Observation, &startAt)
	checkObs("QueryPaths", "undated/", byPage["undated/"].Observation, nil)

	under, err := store.RegisteredPathsUnder(ctx, bucket, "")
	if err != nil {
		t.Fatal(err)
	}
	byUnder := make(map[string]storage.RegisteredPathState, len(under))
	for _, state := range under {
		byUnder[state.Path] = state
	}
	if got := byUnder["dated/"].ObservedFrom; got == nil || !got.Equal(startAt) {
		t.Errorf("RegisteredPathsUnder(dated/).ObservedFrom = %v, want %v", got, startAt)
	}
	if got := byUnder["undated/"].ObservedFrom; got != nil {
		t.Errorf("RegisteredPathsUnder(undated/).ObservedFrom = %v, want nil", got)
	}

	// Verify PublishRegistrationObservation round-trips ObservedFrom and uses RegistrationObservationReplaces.
	claim, err := store.ClaimRegistrationObservation(ctx, bucket, "first/", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	firstObs := storage.ObservationRecord{
		Kind:         observation.KindPrefix,
		Coverage:     observation.CoverageFull,
		Stats:        &storage.StatsRecord{Count: 1, Bytes: datedSize, SizeBytes: &datedSize},
		ObservedFrom: &startAt,
		ObservedAt:   endAt,
		Source:       storage.ObservationSourceLive,
	}
	if published, err := store.PublishRegistrationObservation(ctx, bucket, "first/", claim, firstObs, false); err != nil || !published {
		t.Fatalf("first PublishRegistrationObservation = (%t, %v), want (true, nil)", published, err)
	}
	firstRow, err := store.GetRegisteredPath(ctx, bucket.Owner(), "first/")
	if err != nil {
		t.Fatal(err)
	}
	checkObs("PublishRegistrationObservation", "first/", firstRow.Observation, &startAt)

	// An undated candidate (ObservedFrom == nil) with a later ObservedAt must NOT replace a dated observation.
	replaceClaim, err := store.ClaimRegistrationObservation(ctx, bucket, "first/", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	undatedCandidate := storage.ObservationRecord{
		Kind:        observation.KindPrefix,
		Coverage:    observation.CoverageFull,
		Stats:       &storage.StatsRecord{Count: 2, Bytes: undatedSize, SizeBytes: &undatedSize},
		ObservedAt:  laterAt,
		Source:      storage.ObservationSourceInventory,
		InventoryID: &invID,
		Run:         run,
	}
	if published, err := store.PublishRegistrationObservation(ctx, bucket, "first/", replaceClaim, undatedCandidate, true); err != nil || published {
		t.Fatalf("undated candidate replacing dated = (%t, %v), want (false, nil)", published, err)
	}

	// A candidate with a later ObservedFrom DOES replace it.
	newerCandidate := firstObs
	newerCandidate.ObservedFrom = &endAt
	newerCandidate.ObservedAt = laterAt
	if published, err := store.PublishRegistrationObservation(ctx, bucket, "first/", replaceClaim, newerCandidate, true); err != nil || !published {
		t.Fatalf("newer dated candidate replacing dated = (%t, %v), want (true, nil)", published, err)
	}
	firstRow, err = store.GetRegisteredPath(ctx, bucket.Owner(), "first/")
	if err != nil {
		t.Fatal(err)
	}
	checkObs("PublishRegistrationObservation replace", "first/", firstRow.Observation, &endAt)

	// Promoting an automatic registration to manual (ChooseRegistration) clears observed_from to NULL.
	execAll(t, store.db,
		"INSERT INTO paths (storage_pk, path, registered_at, updated_at, registration_method, kind, coverage, subtree_file_count, subtree_size_bytes, observed_from, observed_at, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_source) "+
			"SELECT storage_pk, 'auto/', '"+formatTime(regAt)+"', '"+formatTime(regAt)+"', 'object_count', 'prefix', 'full', 3, 30, '"+formatTime(startAt)+"', '"+formatTime(endAt)+"', 0, 0, 0, 0, 0, 'live' FROM storage_resources WHERE resource_kind = 'bucket'",
	)
	autoBefore, err := store.GetRegisteredPath(ctx, bucket.Owner(), "auto/")
	if err != nil {
		t.Fatal(err)
	}
	if !autoBefore.RegistrationMethod.Automatic() {
		t.Fatalf("auto/ before promotion = %q, want automatic", autoBefore.RegistrationMethod)
	}
	checkObs("automatic before promotion", "auto/", autoBefore.Observation, &startAt)

	results, err := store.ApplyRegistrations(ctx, bucket, []storage.RegistrationWrite{{Path: "auto/"}}, laterAt)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Err != nil || !results[0].Created {
		t.Fatalf("ApplyRegistrations(auto/) = %+v, want Created=true with no error", results)
	}
	autoAfter, err := store.GetRegisteredPath(ctx, bucket.Owner(), "auto/")
	if err != nil {
		t.Fatal(err)
	}
	if !autoAfter.RegistrationMethod.Manual() || autoAfter.Observation != nil {
		t.Fatalf("auto/ after ChooseRegistration = (method=%q, obs=%+v), want manual with nil observation", autoAfter.RegistrationMethod, autoAfter.Observation)
	}
	var autoRawFrom, autoRawAt sql.NullString
	if err := store.db.QueryRowContext(ctx, "SELECT observed_from, observed_at FROM paths WHERE path = 'auto/'").Scan(&autoRawFrom, &autoRawAt); err != nil {
		t.Fatal(err)
	}
	if autoRawFrom.Valid || autoRawAt.Valid {
		t.Errorf("auto/ raw observed columns after ChooseRegistration = (%+v, %+v), want both NULL", autoRawFrom, autoRawAt)
	}
}

// TestOpenUpgradesSchemaTenBackfillsObservationLineage opens a version 10
// record holding an inventory handle and path observations at its manifest:
// upgrading to version 11 backfills observation_lineage_sha256 = manifest_sha256
// on inventory_handles, enforces the 64-character length constraint, and lets
// subsequent carrying publishes advance untouched observations in O(1).
func TestOpenUpgradesSchemaTenBackfillsObservationLineage(t *testing.T) {
	for _, opening := range recordOpens {
		t.Run(opening.name, func(t *testing.T) {
			path, db := versionOneRecord(t)
			migrateTo(t, db, 10)
			const (
				regAt    = "2026-12-20T09:00:00.000000000Z"
				invAt    = "2026-12-20T10:00:00.000000000Z"
				manifest = "95891e19de409f7709a12624eac958dffecdcc668ee537429457414671bbdbb7"
			)
			execAll(t, db,
				"INSERT INTO machines (machine_pk, machine_id, name, tags, created_at, updated_at) VALUES (1, X'A10000000000000000000000', 'host', '{}', '"+regAt+"', '"+regAt+"')",
				"INSERT INTO record_machine (singleton, machine_pk) VALUES (1, 1)",
				"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, declared_locator, current_locator, machine_pk, live_listing, inventory_retention, created_at, updated_at) VALUES (1, X'F10000000000000000000000', 'work', 'filesystem', 'file:///', 'file:///', 1, 1, 'two', '"+regAt+"', '"+regAt+"')",
				"INSERT INTO inventories (inventory_pk, id, storage_pk, status, imported_at, ownership, location, snapshot, settled_at, launch_options, resupply, coverage, object_count, total_bytes, observed_from, observed_through, manifest_sha256, artifact_state) VALUES (1, X'B10000000000000000000000', 1, 'completed', '"+invAt+"', 'external', '/listings/work', X'', '"+invAt+"', '[]', '[]', 'full', 10, 100, '"+invAt+"', '"+invAt+"', '"+manifest+"', 'available')",
				"INSERT INTO inventory_handles (storage_pk, location, published_at, manifest_sha256, attached_at) VALUES (1, '/listings/work', '"+invAt+"', '"+manifest+"', '"+invAt+"')",
				"UPDATE storage_resources SET inventory_id = X'B10000000000000000000000'",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, observed_from, observed_at, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_inventory_id, observation_source, observation_run) VALUES (1, 1, '', '"+regAt+"', '"+regAt+"', 'directory', 'full', 10, 4096, 100, '"+invAt+"', '"+invAt+"', 0, 0, 0, 0, 0, X'B10000000000000000000000', 'inventory', '"+manifest+"')",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, observed_from, observed_at, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_inventory_id, observation_source, observation_run) VALUES (2, 1, 'a', '"+regAt+"', '"+regAt+"', 'directory', 'full', 4, 4096, 40, '"+invAt+"', '"+invAt+"', 0, 0, 0, 0, 0, X'B10000000000000000000000', 'inventory', '"+manifest+"')",
				"INSERT INTO paths (registration_pk, storage_pk, path, updated_at, registered_at, kind, coverage, subtree_file_count, subtree_allocated_bytes, subtree_size_bytes, observed_from, observed_at, permission_denied_count, nested_mount_count, symlink_count, over_budget_count, io_error_count, observation_inventory_id, observation_source, observation_run) VALUES (3, 1, 'untouched', '"+regAt+"', '"+regAt+"', 'directory', 'full', 6, 4096, 60, '"+invAt+"', '"+invAt+"', 0, 0, 0, 0, 0, X'B10000000000000000000000', 'inventory', '"+manifest+"')",
			)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			store, err := opening.open(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if from, to, ok := store.Upgraded(); !ok || from != 10 || to != latestSchemaVersion {
				t.Fatalf("Upgraded() = (%d, %d, %t), want (10, %d, true)", from, to, ok, latestSchemaVersion)
			}
			assertSchemaVersion(t, path, latestSchemaVersion)

			var lineage sql.NullString
			if err := store.db.QueryRowContext(t.Context(), "SELECT observation_lineage_sha256 FROM inventory_handles WHERE storage_pk = 1").Scan(&lineage); err != nil {
				t.Fatal(err)
			}
			if !lineage.Valid || lineage.String != manifest {
				t.Fatalf("observation_lineage_sha256 = %+v, want %q", lineage, manifest)
			}

			work := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{0xf1}}}
			invID := extid.Payload{0xb1}
			got, err := store.GetRegisteredPath(t.Context(), work.Owner(), "untouched")
			if err != nil || got.Observation == nil || got.Observation.Run != manifest {
				t.Fatalf("untouched after upgrade = (%+v, %v), want Run=%s", got.Observation, err, manifest)
			}

			if opening.name == "OpenRead" {
				return
			}
			// CHECK constraint rejects a non-64-byte lineage stamp.
			if _, err := store.db.ExecContext(t.Context(), "UPDATE inventory_handles SET observation_lineage_sha256 = 'short' WHERE storage_pk = 1"); err == nil {
				t.Fatal("CHECK constraint allowed a short observation_lineage_sha256")
			}

			// A carrying publish after upgrade advances untouched via lineage in O(1).
			walked := time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC)
			nextManifest := strings.Repeat("2", 64)
			size := int64(50)
			update := storage.InventoryVersionUpdate{
				Expected:       storage.InventoryVersion{InventoryID: invID, ManifestSHA256: manifest},
				ManifestSHA256: nextManifest,
				PublishedAt:    walked,
				Totals:         storage.InventoryTotals{ObjectCount: new(int64(11)), TotalBytes: new(int64(110))},
				Coverage:       storage.InventoryCoverageFull,
				Read: storage.PathRead{
					StorageID: work,
					Path:      "a",
					Source:    storage.ObservationSourceLive,
					BeganAt:   walked,
					EndedAt:   walked,
					Captured:  map[string]bool{"a": true},
					Found: map[string]storage.ObservationRecord{
						"a": {Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 5, Bytes: size, SizeBytes: &size}},
					},
				},
				Ancestors: []storage.AncestorObservation{
					{Path: "", Record: storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 11, Bytes: 110, SizeBytes: new(int64(110))}}},
				},
				KeepsOthers: true,
			}
			if _, err := store.PublishInventoryVersion(t.Context(), work, update); err != nil {
				t.Fatal(err)
			}
			var rawRun string
			if err := store.db.QueryRowContext(t.Context(), "SELECT observation_run FROM paths WHERE path = 'untouched'").Scan(&rawRun); err != nil {
				t.Fatal(err)
			}
			if rawRun != manifest {
				t.Errorf("untouched raw observation_run = %s, want original lineage %s", rawRun, manifest)
			}
			got, err = store.GetRegisteredPath(t.Context(), work.Owner(), "untouched")
			if err != nil || got.Observation == nil || got.Observation.Run != nextManifest {
				t.Errorf("untouched after carrying publish = (%+v, %v), want Run=%s", got.Observation, err, nextManifest)
			}
		})
	}
}
