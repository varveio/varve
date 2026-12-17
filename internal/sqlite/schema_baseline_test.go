// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestFreshRecordIsAtLatestVersion opens a new record and finds it at the
// latest schema version, stamped with Varve's application ID, without the machine slug
// or the seven inventory fields no writer sets, with the counts of what a
// subtree's and a result's sums leave out, with registered paths, their
// tags and attributes in paths, path_tags and path_attributes, each
// registration keyed by its own registration_pk, and with the stored JSON
// of figures in BLOB columns.
func TestFreshRecordIsAtLatestVersion(t *testing.T) {
	path := freshRecord(t)
	assertSchemaVersion(t, path, latestSchemaVersion)

	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	assertPragma(t, store.db, "application_id", "1448236593")

	dropped := map[string][]string{
		"machines": {"slug"},
		"inventories": {
			"attempt_accepted_at",
			"predecessor_attempt_id",
			"swath_attempt_id",
			"resume_reason",
			"error_class",
			"error_reason",
			"engine_outcome",
		},
	}
	for table, columns := range dropped {
		for _, column := range columns {
			var count int
			err := store.db.QueryRow("SELECT count(*) FROM pragma_table_info(?) WHERE name = ?", table, column).Scan(&count)
			if err != nil {
				t.Fatal(err)
			}
			if count != 0 {
				t.Errorf("%s.%s is in the schema", table, column)
			}
		}
	}

	added := map[string][]string{
		"paths":       {"subtree_unsized_files", "subtree_unmeasured_entries"},
		"inventories": {"unsized_files", "unmeasured_entries"},
	}
	for table, columns := range added {
		for _, column := range columns {
			var notNull int
			var fallback string
			err := store.db.QueryRow("SELECT \"notnull\", dflt_value FROM pragma_table_info(?) WHERE name = ?", table, column).Scan(&notNull, &fallback)
			if err != nil {
				t.Fatalf("%s.%s: %v", table, column, err)
			}
			if notNull != 1 || fallback != "0" {
				t.Errorf("%s.%s is not NOT NULL DEFAULT 0", table, column)
			}
		}
	}

	objects := map[string]string{
		"paths":                            "table",
		"path_tags":                        "table",
		"path_attributes":                  "table",
		"path_tags_key_storage_path_idx":   "index",
		"path_attributes_inventory_idx":    "index",
		"prefixes":                         "",
		"prefix_tags":                      "",
		"prefix_attributes":                "",
		"prefix_tags_key_storage_path_idx": "",
		"prefix_attributes_inventory_idx":  "",
	}
	for name, want := range objects {
		var kind string
		if err := store.db.QueryRow("SELECT coalesce(max(type), '') FROM sqlite_master WHERE name = ?", name).Scan(&kind); err != nil {
			t.Fatal(err)
		}
		if kind != want {
			t.Errorf("%s is %q in the schema, want %q", name, kind, want)
		}
	}

	var keyType string
	var key int
	if err := store.db.QueryRow("SELECT type, pk FROM pragma_table_info('paths') WHERE name = 'registration_pk'").Scan(&keyType, &key); err != nil {
		t.Fatalf("paths.registration_pk: %v", err)
	}
	if keyType != "INTEGER" || key != 1 {
		t.Errorf("paths.registration_pk is %s with pk %d, want the INTEGER primary key", keyType, key)
	}
	var unique int
	err = store.db.QueryRow(`SELECT count(*)
FROM pragma_index_list('paths') AS list
WHERE list."unique" = 1
  AND (
    SELECT group_concat(name, ',')
    FROM (
      SELECT name
      FROM pragma_index_info(list.name)
      ORDER BY seqno
    )
  ) = 'storage_pk,path'`).Scan(&unique)
	if err != nil {
		t.Fatal(err)
	}
	if unique != 1 {
		t.Errorf("paths has %d unique (storage_pk, path) indexes, want 1", unique)
	}
	wantStoredJSONColumns(t, store.db)
}

// TestRecordTablesAreStrictAndRefuseBadCountersAndAttributes finds every
// table of a fresh record STRICT, and writes, each in a transaction it rolls
// back, a negative inventory counter, an attribute value that is not a JSON
// string, number or boolean, and an empty attribute key, and finds each
// refused by the check that names it while a valid write passes.
func TestRecordTablesAreStrictAndRefuseBadCountersAndAttributes(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	if _, err := store.SetPathAttributes(ctx, id, "runs/", map[string]storage.AttributeValue{"owner": "ana"}, now); err != nil {
		t.Fatal(err)
	}
	execAll(t, store.db, `INSERT INTO inventories (id, storage_pk, status, requested_at, attempt, auth_mode, ownership)
SELECT X'000000000000000000000001', storage_pk, 'running', 't', 1, 'anonymous', 'managed'
FROM storage_resources`)

	rows, err := store.db.Query("SELECT name, strict FROM pragma_table_list WHERE schema = 'main' AND type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version'")
	if err != nil {
		t.Fatal(err)
	}
	tables := 0
	for rows.Next() {
		var name string
		var strict int
		if err := rows.Scan(&name, &strict); err != nil {
			t.Fatal(err)
		}
		tables++
		if strict != 1 {
			t.Errorf("table %s is not STRICT", name)
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if tables != 13 {
		t.Errorf("found %d tables, want 13", tables)
	}

	writes := []struct {
		name      string
		statement string
		want      string
	}{
		{"object count", "UPDATE inventories SET object_count = %s", "object_count >= 0"},
		{"total bytes", "UPDATE inventories SET total_bytes = %s", "total_bytes >= 0"},
		{"entries listed", "UPDATE inventories SET progress_entries_listed = %[1]s, progress_as_of = iif(%[1]s IS NULL, NULL, 't')", "progress_entries_listed >= 0"},
		{"entries retained", "UPDATE inventories SET progress_entries_retained = %s", "progress_entries_retained >= 0"},
		{"object bytes listed", "UPDATE inventories SET progress_object_bytes_listed = %s", "progress_object_bytes_listed >= 0"},
		{"attribute value", "UPDATE path_attributes SET value_json = %s", "json_valid(value_json)"},
		{"attribute key", "UPDATE path_attributes SET key = %s", "length(key) > 0"},
	}
	values := map[string]struct{ good, bad []string }{
		"attribute value": {
			good: []string{`'"ana"'`, "'0'", "'-1.5'", "'true'", "'false'"},
			bad:  []string{"'null'", "'[]'", `'{"a":1}'`, "'ana'", `'"ana'`, "''"},
		},
		"attribute key": {good: []string{"'team'"}, bad: []string{"''"}},
	}
	for _, write := range writes {
		cases, ok := values[write.name]
		if !ok {
			cases.good, cases.bad = []string{"NULL", "0", "1"}, []string{"-1"}
		}
		for _, value := range append(cases.good, cases.bad...) {
			refused := slices.Contains(cases.bad, value)
			t.Run(write.name+" "+value, func(t *testing.T) {
				tx, err := store.db.Begin()
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()

				_, err = tx.Exec(fmt.Sprintf(write.statement, value))
				if !refused && err != nil {
					t.Fatalf("write = %v, want it accepted", err)
				}
				if refused && (err == nil || !isConstraint(err) || !strings.Contains(err.Error(), "CHECK constraint failed: "+write.want)) {
					t.Fatalf("write = %v, want a constraint error naming %q", err, write.want)
				}
			})
		}
	}
}

// TestIDPayloadNamesOneMachineOrStorage writes, by insert and by update, a
// machine, Filesystem or Bucket ID payload that another of them holds, and a
// payload stored as text, each in a transaction it rolls back, and finds
// each write refused by the constraint that names it.
func TestIDPayloadNamesOneMachineOrStorage(t *testing.T) {
	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const (
		machineID    = "X'000000000000000000000001'"
		filesystemID = "X'000000000000000000000002'"
		bucketID     = "X'000000000000000000000003'"
		freeID       = "X'000000000000000000000009'"
	)
	execAll(t, store.db,
		machineInsert(machineID, "host"),
		filesystemInsert(filesystemID, "/a"),
		bucketInsert(bucketID, "archive"),
	)

	const (
		takenByStorage = "machine ID already in use by a storage"
		takenByMachine = "storage ID already in use by a machine"
		takenInStorage = "UNIQUE constraint failed: storage_resources.storage_id"
		textID         = "cannot store TEXT value in BLOB column"
	)
	writes := []struct {
		name      string
		statement string
		want      string
	}{
		{"insert machine with Filesystem ID", machineInsert(filesystemID, "other"), takenByStorage},
		{"insert machine with Bucket ID", machineInsert(bucketID, "other"), takenByStorage},
		{"update machine to Bucket ID", "UPDATE machines SET machine_id = " + bucketID + " WHERE name = 'host'", takenByStorage},
		{"insert Filesystem with machine ID", filesystemInsert(machineID, "/b"), takenByMachine},
		{"insert Bucket with machine ID", bucketInsert(machineID, "other"), takenByMachine},
		{"update Bucket to machine ID", "UPDATE storage_resources SET storage_id = " + machineID + " WHERE slug = 'archive'", takenByMachine},
		{"insert Bucket with Filesystem ID", bucketInsert(filesystemID, "other"), takenInStorage},
		{"insert Filesystem with Bucket ID", filesystemInsert(bucketID, "/b"), takenInStorage},
		{"update Bucket to Filesystem ID", "UPDATE storage_resources SET storage_id = " + filesystemID + " WHERE slug = 'archive'", takenInStorage},
		{"insert machine with text ID", machineInsert("'abcdefghijkl'", "other"), textID},
		{"insert Bucket with text ID", bucketInsert("'abcdefghijkl'", "other"), textID},
		{"update machine to text ID", "UPDATE machines SET machine_id = 'abcdefghijkl' WHERE name = 'host'", textID},
	}
	for _, write := range writes {
		t.Run(write.name, func(t *testing.T) {
			tx, err := store.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()

			_, err = tx.Exec(write.statement)
			if err == nil || !isConstraint(err) || !strings.Contains(err.Error(), write.want) {
				t.Fatalf("write = %v, want a constraint error naming %q", err, write.want)
			}
		})
	}

	// A payload no other row holds is written.
	execAll(t, store.db,
		machineInsert(freeID, "other"),
		"UPDATE storage_resources SET storage_id = X'00000000000000000000000a' WHERE slug = 'archive'",
	)
}

// machineInsert, filesystemInsert and bucketInsert write one row with the
// ID literal id; a Filesystem's machine is the one named host.
func machineInsert(id, name string) string {
	return "INSERT INTO machines (machine_id, name, created_at, updated_at) VALUES (" + id + ", '" + name + "', 't', 't')"
}

func filesystemInsert(id, locator string) string {
	return "INSERT INTO storage_resources (storage_id, resource_kind, declared_locator, current_locator, machine_pk, created_at, updated_at) " +
		"VALUES (" + id + ", 'filesystem', '" + locator + "', '" + locator + "', (SELECT machine_pk FROM machines WHERE name = 'host'), 't', 't')"
}

func bucketInsert(id, slug string) string {
	return "INSERT INTO storage_resources (storage_id, slug, resource_kind, created_at, updated_at) VALUES (" + id + ", '" + slug + "', 'bucket', 't', 't')"
}

// TestTagAndInventoryFolderLookupsSeekTheirIndexes asks SQLite how it runs
// the own-contents tag lookup, the inventory folder status write and the
// reads of the own figures under a path, and finds each seeking the index
// built for the fields it filters by.
func TestTagAndInventoryFolderLookupsSeekTheirIndexes(t *testing.T) {
	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	lookups := []struct {
		file  string
		query string
		want  string
	}{
		{"query_tags.sql", "ListOwnContentsRows", "USING COVERING INDEX path_tags_key_storage_path_idx (key=?)"},
		{"inventory_attempt.sql", "SetInventoryFolderStatus", "USING COVERING INDEX path_attributes_inventory_idx (value_json=?)"},
		{"figures.sql", "ListOwnFiguresUnder", "SEARCH paths USING INDEX sqlite_autoindex_paths_1 (storage_pk=? AND path>? AND path<?)"},
		{"figures.sql", "SumOwnFilesUnder", "SEARCH paths USING INDEX sqlite_autoindex_paths_1 (storage_pk=? AND path>? AND path<?)"},
		{"figures.sql", "ListOwnClassesUnder", "SEARCH path_own_classes USING INDEX sqlite_autoindex_path_own_classes_1 (storage_pk=? AND path>? AND path<?)"},
	}
	for _, lookup := range lookups {
		t.Run(lookup.query, func(t *testing.T) {
			plan := queryPlan(t, store, namedQuery(t, lookup.file, lookup.query))
			if !strings.Contains(plan, lookup.want) {
				t.Fatalf("plan of %s:\n%s\nwant %q", lookup.query, plan, lookup.want)
			}
		})
	}
}

// namedQuery reads the statement sqlc names query from queries/file, with
// each sqlc.arg in place of a bare parameter.
func namedQuery(t *testing.T, file, query string) string {
	t.Helper()

	source, err := os.ReadFile(filepath.Join("queries", file))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(string(source), "-- name: "+query+" ")
	if !found {
		t.Fatalf("%s names no %s", file, query)
	}
	statement, _, _ := strings.Cut(rest, "-- name: ")
	_, statement, _ = strings.Cut(statement, "\n")

	return regexp.MustCompile(`sqlc\.arg\(\w+\)`).ReplaceAllString(statement, "?")
}

// queryPlan answers SQLite's EXPLAIN QUERY PLAN of statement, with an empty
// string for each parameter, one step per line.
func queryPlan(t *testing.T, store *Store, statement string) string {
	t.Helper()

	args := make([]any, strings.Count(statement, "?"))
	for i := range args {
		args[i] = ""
	}
	rows, err := store.db.Query("EXPLAIN QUERY PLAN "+statement, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	return plan.String()
}

// TestInventoryDirectoryMayRecordNoSize publishes a directory read from an
// inventory with a file count and neither size, as the root is with no row
// for its own blocks, and reads it back with both unknown. A live directory
// and a path with a file count still need a size.
func TestInventoryDirectoryMayRecordNoSize(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	observedAt := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	inventory := extid.Payload{9}
	observation := storage.ObservationRecord{
		Source:      storage.ObservationSourceInventory,
		InventoryID: &inventory,
		Run:         strings.Repeat("a", 64),
		Kind:        observation.KindDirectory,
		Coverage:    observation.CoverageFull,
		Stats:       &storage.StatsRecord{Count: 2},
		ObservedAt:  observedAt,
	}

	publishObservation(t, store, id, "", observation)

	stored, err := store.GetRegisteredPath(ctx, id.Owner(), "")
	if err != nil || stored.Observation == nil || stored.Observation.Stats == nil {
		t.Fatalf("read root = (%+v, %v)", stored, err)
	}
	if stats := stored.Observation.Stats; stats.Count != 2 || stats.SizeBytes != nil || stats.AllocatedBytes != nil {
		t.Fatalf("root stats = %+v, want 2 files and no size", stats)
	}

	// Each change is refused for the missing size alone: with a size, the
	// same change is accepted.
	for _, change := range []string{
		`observation_source = 'live', observation_run = NULL, observation_inventory_id = NULL`,
		`kind = 'prefix'`,
		`kind = 'object_and_prefix', entry_size_bytes = 1`,
	} {
		if _, err := store.db.ExecContext(ctx, `UPDATE paths SET `+change+` WHERE path = ''`); err == nil {
			t.Errorf("schema accepted %s with no size", change)
		}
		if err := acceptedThenUndone(ctx, store, `UPDATE paths SET `+change+`, subtree_size_bytes = 1 WHERE path = ''`); err != nil {
			t.Errorf("schema refused %s with a size: %v", change, err)
		}
	}
}

// acceptedThenUndone runs statement in a transaction it rolls back.
func acceptedThenUndone(ctx context.Context, store *Store, statement string) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, statement)
	return err
}

// TestLeftOutCountsRoundTrip writes the counts of what an observation's
// and an inventory result's sums leave out, and reads them back as they
// were written. A path with no subtree cannot hold such a count.
func TestLeftOutCountsRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	leftOut := storage.LeftOut{UnsizedFiles: 1, UnmeasuredEntries: 4}
	stats := &storage.StatsRecord{Count: 2, SizeBytes: new(int64(5)), AllocatedBytes: new(int64(8192)), LeftOut: leftOut}
	publishObservation(t, store, id, "", storage.ObservationRecord{
		Source:      storage.ObservationSourceInventory,
		InventoryID: &extid.Payload{9},
		Run:         strings.Repeat("a", 64),
		Kind:        observation.KindDirectory,
		Coverage:    observation.CoverageFull,
		Stats:       stats,
		ObservedAt:  time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
	})
	stored, err := store.GetRegisteredPath(ctx, id.Owner(), "")
	if err != nil || stored.Observation == nil || stored.Observation.Stats == nil {
		t.Fatalf("read root = (%+v, %v)", stored, err)
	}
	if got := stored.Observation.Stats.LeftOut; got != leftOut {
		t.Fatalf("root left out = %+v, want %+v", got, leftOut)
	}

	bucket := testInventoryBucket(t, store, 7)
	inventory := storage.ExternalInventory{
		ID:         extid.Payload{0xe1, 1},
		StorageID:  bucket,
		Location:   "gs://listings/archive/",
		ImportedAt: inventoryTestTime,
		Result: storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         new(int64(3)),
			SizeBytes:         new(int64(2)),
			LeftOut:           storage.LeftOut{UnsizedFiles: 1},
			ListingStartedAt:  &inventoryTestTime,
			ListingFinishedAt: inventoryTestTime,
			ManifestSHA256:    strings.Repeat("c", 64),
		},
	}
	if _, _, err := store.InsertExternalInventory(ctx, inventory); err != nil {
		t.Fatal(err)
	}
	record, err := store.GetInventoryRecord(ctx, inventory.ID)
	if err != nil || record.Result == nil || record.Result.LeftOut != inventory.Result.LeftOut {
		t.Fatalf("inventory = (%+v, %v), want left out %+v", record.Result, err, inventory.Result.LeftOut)
	}

	// A registered path never observed has no subtree, and so no count.
	if _, err := store.db.ExecContext(ctx, `INSERT INTO paths (storage_pk, path, updated_at, registered_at)
		SELECT storage_pk, 'plain', updated_at, registered_at FROM paths WHERE path = ''`); err != nil {
		t.Fatal(err)
	}
	for _, counter := range []string{"subtree_unsized_files", "subtree_unmeasured_entries"} {
		if _, err := store.db.ExecContext(ctx, `UPDATE paths SET `+counter+` = 1 WHERE path = 'plain'`); err == nil {
			t.Errorf("schema kept %s without the subtree", counter)
		}
	}
}
