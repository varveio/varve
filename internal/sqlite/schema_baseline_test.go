// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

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

// TestFreshRecordIsAtLatestVersion opens a new record and verifies the v0.5
// baseline layout: application_id = VRV1, user_version = 3, schema version 1,
// path_pk surrogate keying, Option C path_attributes, 16-column observations,
// storages.attributes, and clean inventories/inventory_selections parity.
func TestFreshRecordIsAtLatestVersion(t *testing.T) {
	path := freshRecord(t)
	assertSchemaVersion(t, path, latestSchemaVersion)

	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	assertPragma(t, store.db, "application_id", "1448236593")
	assertPragma(t, store.db, "user_version", "3")

	dropped := map[string][]string{
		"machines":       {"name"},
		"cloud_accounts": {"display_name", "cloud_provider"},
		"storages":       {"inventory_id", "declared_locator", "current_locator", "marker_expected"},
		"inventories": {
			"id",
			"engine_phase",
			"progress_phase",
			"progress_entries_listed",
			"progress_entries_retained",
			"progress_object_bytes_listed",
			"progress_allocated_bytes",
			"progress_as_of",
			"dataset_bytes",
			"object_count",
			"total_bytes",
			"settled_at",
			"requested_at",
			"imported_at",
			"observed_through",
		},
		"paths": {
			"registration_pk",
			"kind",
			"coverage",
			"entry_modified_at",
			"subtree_newest_modified_at",
			"subtree_unsized_files",
			"subtree_unmeasured_entries",
			"evidence_started_at",
			"current_through",
			"observation_from_report",
			"permission_denied_count",
			"nested_mount_count",
			"symlink_count",
			"over_budget_count",
			"io_error_count",
			"unread_entries_only",
			"observation_run",
			"version_inventory_id",
			"version_manifest_sha256",
		},
		"path_tags":       {"storage_pk", "path"},
		"path_attributes": {"storage_pk", "path", "value_json", "num"},
	}
	for table, columns := range dropped {
		for _, column := range columns {
			var count int
			err := store.db.QueryRow("SELECT count(*) FROM pragma_table_xinfo(?) WHERE name = ?", table, column).Scan(&count)
			if err != nil {
				t.Fatal(err)
			}
			if count != 0 {
				t.Errorf("%s.%s is in the schema", table, column)
			}
		}
	}

	present := map[string][]string{
		"storages":             {"kind", "resource_kind", "filesystem_uri", "protocol", "options", "reader", "attributes", "registration_generation"},
		"inventories":          {"inventory_id", "origin", "commit_key", "committed_manifest_sha256", "imported_from", "report_format", "hierarchical_namespace", "unsized_files", "unmeasured_entries"},
		"inventory_selections": {"inventory_pk", "figures_manifest_sha256", "figures_registration_generation", "profiles_manifest_sha256", "observation_lineage_sha256"},
		"paths": {
			"path_pk",
			"observed_kind",
			"observation_coverage",
			"entry_size_bytes",
			"entry_allocated_bytes",
			"entry_last_modified_at",
			"subtree_file_count",
			"subtree_size_bytes",
			"subtree_allocated_bytes",
			"subtree_last_modified_at",
			"observed_from",
			"observed_at",
			"current_through_at",
			"observation_source",
			"observation_inventory_id",
			"observation_version_stamp_sha256",
			"observation_details",
		},
		"path_tags":       {"path_pk", "key", "value"},
		"path_attributes": {"path_pk", "key", "kind", "value", "numeric_value"},
	}
	for table, columns := range present {
		for _, column := range columns {
			var count int
			if err := store.db.QueryRow("SELECT count(*) FROM pragma_table_xinfo(?) WHERE name = ?", table, column).Scan(&count); err != nil {
				t.Fatalf("%s.%s: %v", table, column, err)
			}
			if count != 1 {
				t.Errorf("%s.%s missing from schema", table, column)
			}
		}
	}

	objects := map[string]string{
		"storages":                        "table",
		"storage_resources":               "",
		"bucket_bindings":                 "",
		"remote_filesystem_bindings":      "",
		"inventory_handles":               "",
		"path_own_classes":                "",
		"paths":                           "table",
		"path_tags":                       "table",
		"path_attributes":                 "table",
		"path_tags_key_value_idx":         "index",
		"path_attributes_one_value":       "trigger",
		"path_attributes_key_value_idx":   "index",
		"path_attributes_key_numeric_idx": "index",
		"paths_automatic_idx":             "index",
		"path_tags_key_storage_path_idx":  "",
		"path_attributes_inventory_idx":   "",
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
	if err := store.db.QueryRow("SELECT type, pk FROM pragma_table_info('paths') WHERE name = 'path_pk'").Scan(&keyType, &key); err != nil {
		t.Fatalf("paths.path_pk: %v", err)
	}
	if keyType != "INTEGER" || key != 1 {
		t.Errorf("paths.path_pk is %s with pk %d, want the INTEGER primary key", keyType, key)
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

// TestRecordTablesAreStrictAndRefuseBadCountersAndAttributes verifies every
// table is STRICT and checks constraints on inventories, path_attributes
// (Option C), storages.attributes, and inventory_selections FK behavior.
func TestRecordTablesAreStrictAndRefuseBadCountersAndAttributes(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	registerTestPath(t, store, id, "runs/", storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"owner": "ana"}}, now)
	execAll(t, store.db, `INSERT INTO inventories (inventory_id, storage_pk, status, created_at, attempt, auth_mode, ownership, finished_at, coverage, file_count, observed_from, observed_at, published_at, manifest_sha256)
SELECT X'000000000000000000000001', storage_pk, 'completed', 0, 1, 'anonymous', 'managed', 0, 'full', 0, 0, 0, 0, X'`+strings.Repeat("a", 64)+`'
FROM storages`)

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
	if tables != 12 {
		t.Errorf("found %d tables, want 12", tables)
	}

	writes := []struct {
		name      string
		statement string
		good      []string
		bad       []string
	}{
		{
			name:      "object count",
			statement: "UPDATE inventories SET file_count = %s",
			good:      []string{"0", "1"},
			bad:       []string{"NULL", "-1"},
		},
		{
			name:      "total bytes",
			statement: "UPDATE inventories SET size_bytes = %s",
			good:      []string{"NULL", "0", "1"},
			bad:       []string{"-1"},
		},
		{
			name:      "storage attributes",
			statement: "UPDATE storages SET attributes = %s",
			good:      []string{"'{}'", `'{"a":1}'`},
			bad:       []string{"'[]'", "'null'", "'not json'"},
		},
		{
			name:      "attribute key",
			statement: "UPDATE path_attributes SET key = %s",
			good:      []string{"'team'"},
			bad:       []string{"''", "'" + strings.Repeat("k", 129) + "'"},
		},
		{
			name:      "attribute kind and num",
			statement: "UPDATE path_attributes SET %s",
			good: []string{
				"kind = 's', value = '', numeric_value = NULL",
				"kind = 'n', value = '1.5', numeric_value = 1.5",
				"kind = 'b', value = 'true', numeric_value = NULL",
				"kind = 'b', value = 'false', numeric_value = NULL",
				"kind = 'm', value = 'tag1', numeric_value = NULL",
			},
			bad: []string{
				"kind = 'x', value = 'a', numeric_value = NULL",
				"kind = 'n', value = '1', numeric_value = NULL",
				"kind = 's', value = '1', numeric_value = 1.0",
				"kind = 'b', value = 'yes', numeric_value = NULL",
				"kind = 'm', value = '', numeric_value = NULL",
				"kind = 'm', value = '" + strings.Repeat("m", 1025) + "', numeric_value = NULL",
			},
		},
	}
	for _, write := range writes {
		for _, value := range append(slices.Clone(write.good), write.bad...) {
			refused := slices.Contains(write.bad, value)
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
				if refused && (err == nil || !isConstraint(err)) {
					t.Fatalf("write = %v, want a constraint error", err)
				}
			})
		}
	}

	// A trigger refuses two scalar rows for the same (path_pk, key).
	if err := acceptedThenUndone(context.Background(), store, `INSERT INTO path_attributes (path_pk, key, kind, value, numeric_value)
		SELECT path_pk, 'owner', 's', 'bob', NULL FROM paths WHERE path = 'runs/'`); err == nil || !isConstraint(err) {
		t.Fatalf("duplicate scalar row err = %v, want constraint error", err)
	}

	// Deleting an in-use inventory fails (ON DELETE NO ACTION), while deleting
	// the owning storage cascades both inventory_selections and inventories.
	execAll(t, store.db, `INSERT INTO inventory_selections (storage_pk, inventory_pk, manifest_sha256, put_in_use_at)
		SELECT storage_pk, inventory_pk, manifest_sha256, 0 FROM inventories`)
	if err := acceptedThenUndone(context.Background(), store, `DELETE FROM inventories`); err == nil || !isConstraint(err) {
		t.Fatalf("deleting in-use inventory err = %v, want FK constraint error", err)
	}
	if err := acceptedThenUndone(context.Background(), store, `DELETE FROM storages`); err != nil {
		t.Fatalf("deleting storage with in-use inventory failed: %v", err)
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
		takenByStorage = "slug or id already in use by a storage"
		takenByMachine = "slug or id already in use by a machine"
		takenInStorage = "storage already present"
		machineChanged = "or the machine id changed"
		storageChanged = "a storage never changes its id, kind or identity"
		textID         = "cannot store TEXT value in BLOB column"
	)
	writes := []struct {
		name      string
		statement string
		want      string
	}{
		{"insert machine with Filesystem ID", machineInsert(filesystemID, "other"), takenByStorage},
		{"insert machine with Bucket ID", machineInsert(bucketID, "other"), takenByStorage},
		{"update machine to Bucket ID", "UPDATE machines SET machine_id = " + bucketID + " WHERE slug = 'host'", machineChanged},
		{"insert Filesystem with machine ID", filesystemInsert(machineID, "/b"), takenByMachine},
		{"insert Bucket with machine ID", bucketInsert(machineID, "other"), takenByMachine},
		{"update Bucket to machine ID", "UPDATE storages SET storage_id = " + machineID + " WHERE slug = 'archive'", storageChanged},
		{"insert Bucket with Filesystem ID", bucketInsert(filesystemID, "other"), takenInStorage},
		{"insert Filesystem with Bucket ID", filesystemInsert(bucketID, "/b"), takenInStorage},
		{"update Bucket to Filesystem ID", "UPDATE storages SET storage_id = " + filesystemID + " WHERE slug = 'archive'", storageChanged},
		{"insert machine with text ID", machineInsert("'abcdefghijkl'", "other"), textID},
		{"insert Bucket with text ID", bucketInsert("'abcdefghijkl'", "other"), textID},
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
	execAll(t, store.db, machineInsert(freeID, "other"))
}

func machineInsert(id, name string) string {
	return "INSERT INTO machines (machine_id, slug, created_at, updated_at) VALUES (" + id + ", '" + name + "', 0, 0)"
}

func filesystemInsert(id, path string) string {
	return "INSERT INTO storages (storage_id, kind, filesystem_uri, machine_pk, marker_required, created_at, updated_at) " +
		"VALUES (" + id + ", 'machine_filesystem', 'file://" + path + "', (SELECT machine_pk FROM machines WHERE slug = 'host'), 0, 0, 0)"
}

func bucketInsert(id, slug string) string {
	return "INSERT INTO storages (storage_id, slug, kind, protocol, options, reader, bucket_namespace, bucket_name, anonymous, created_at, updated_at) " +
		"VALUES (" + id + ", '" + slug + "', 'bucket', 's3', '{}', 'server', 'aws', '" + slug + "', 0, 0, 0)"
}

// TestTagAndInventoryFolderLookupsSeekTheirIndexes verifies SQLite uses the
// v0.5 covering indexes for tag, Option C inventory folder, and own-figures
// queries, and reads the attributes of a list of paths path by path.
func TestTagAndInventoryFolderLookupsSeekTheirIndexes(t *testing.T) {
	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// attributesOfEachPath seeks each path of a list, then that path's keys.
	// The other order reads the list again for every path that has the key.
	const attributesOfEachPath = "SEARCH p USING COVERING INDEX paths_storage_path_idx (storage_pk=? AND path=?)\n" +
		"SEARCH attribute USING PRIMARY KEY (path_pk=? AND key=?)"

	lookups := []struct {
		file  string
		query string
		want  string
	}{
		{"query_tags.sql", "ListOwnContentsRows", "USING COVERING INDEX path_tags_key_value_idx (key=?)"},
		{"inventory_attempt.sql", "SetInventoryFolderStatus", "USING COVERING INDEX path_attributes_key_value_idx (key=? AND value=? AND kind=?)"},
		{"figures.sql", "ListOwnFiguresUnder", "SEARCH paths USING INDEX paths_storage_path_idx (storage_pk=? AND path>? AND path<?)"},
		{"figures.sql", "SumOwnFilesUnder", "SEARCH paths USING INDEX paths_storage_path_idx (storage_pk=? AND path>? AND path<?)"},
		{"figures.sql", "ListStorageClassTotalsUnder", "SEARCH p USING COVERING INDEX paths_storage_path_idx (storage_pk=? AND path>? AND path<?)"},
		{"query_attributes.sql", "ListAttributesOfKeys", "SCAN member VIRTUAL TABLE INDEX 1:\n" + attributesOfEachPath},
		{"query_attributes.sql", "CountAttributeKeys", "SCAN matched VIRTUAL TABLE INDEX 1:\nSEARCH p USING COVERING INDEX paths_storage_path_idx (storage_pk=? AND path=?)\nSEARCH attribute USING PRIMARY KEY (path_pk=?)"},
		{"figures.sql", "ListAutomaticPaths", "USING COVERING INDEX paths_automatic_idx (storage_pk=?)"},
		{"query_attributes.sql", "CountAttributeFacets", "SCAN matched VIRTUAL TABLE INDEX 1:\n" + attributesOfEachPath},
		{"query_attributes.sql", "ListAttributeSortKeys", "SEARCH p USING COVERING INDEX paths_storage_path_idx (storage_pk=?)\nSEARCH attribute USING PRIMARY KEY (path_pk=? AND key=?)\n"},
		{"refresh.sql", "ListRefreshTargetPaths", "SEARCH paths USING INDEX paths_storage_path_idx (storage_pk=? AND path>? AND path<?)"},
		{"paths.sql", "DeleteAutomaticAtOrUnder", "(storage_pk=? AND path>? AND path<?)"},
		{"inventories.sql", "ListInventoryPage", "SCAN inventories USING INDEX inventories_created_idx"},
		{"inventories.sql", "ListStorageInventoryPage", "SEARCH inventories USING INDEX inventories_storage_created_idx (storage_pk=?)"},
		{"query_attributes.sql", "ListAttributeSortKeysOfPaths", "SCAN matched VIRTUAL TABLE INDEX 1:\n" + attributesOfEachPath},
	}
	for _, lookup := range lookups {
		t.Run(lookup.query, func(t *testing.T) {
			plan := queryPlan(t, store, namedQuery(t, lookup.file, lookup.query))
			if !strings.Contains(plan, lookup.want) {
				t.Fatalf("plan of %s:\n%s\nwant %q", lookup.query, plan, lookup.want)
			}
		})
	}

	// A page is read in the order of its index, a sort key a path in the
	// order of the paths, and the paths of a status once.
	for query, file := range map[string]string{"ListInventoryPage": "inventories.sql", "ListStorageInventoryPage": "inventories.sql", "ListAttributeSortKeys": "query_attributes.sql"} {
		if plan := queryPlan(t, store, namedQuery(t, file, query)); strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("plan of %s sorts:\n%s", query, plan)
		}
	}
	if plan := queryPlan(t, store, namedQuery(t, "status.sql", "ReadStatusCounts")); strings.Count(plan, "SCAN p\n")+strings.Count(plan, "SCAN p USING") != 1 {
		t.Errorf("plan of ReadStatusCounts reads the paths more than once:\n%s", plan)
	}
}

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

	statement = regexp.MustCompile(`sqlc\.embed\((\w+)\)`).ReplaceAllString(statement, "$1.*")
	return regexp.MustCompile(`sqlc\.(n?arg\(\w+\)|slice\('\w+'\))`).ReplaceAllString(statement, "?")
}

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
// inventory with a file count and neither size, and reads it back with both
// unknown. A live directory and a prefix with a file count still need a size
// (unless subtree_unsized_file_count > 0 in observation_details).
func TestInventoryDirectoryMayRecordNoSize(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	observedAt := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	inventory := extid.Payload{9}
	obs := storage.ObservationRecord{
		Source:      storage.ObservationSourceInventory,
		InventoryID: &inventory,
		Run:         strings.Repeat("a", 64),
		Kind:        observation.KindDirectory,
		Coverage:    observation.CoverageFull,
		Stats:       &storage.StatsRecord{Count: 2},
		ObservedAt:  observedAt,
	}

	publishObservation(t, store, id, "", obs)

	stored, err := store.GetRegisteredPath(ctx, id.Owner(), "")
	if err != nil || stored.Observation == nil || stored.Observation.Stats == nil {
		t.Fatalf("read root = (%+v, %v)", stored, err)
	}
	if stats := stored.Observation.Stats; stats.Count != 2 || stats.SizeBytes != nil || stats.AllocatedBytes != nil {
		t.Fatalf("root stats = %+v, want 2 files and no size", stats)
	}

	// Asymmetric lineage nullability: inventory observation allows NULL
	// observation_inventory_id with a stamp, while live requires both or neither.
	if err := acceptedThenUndone(ctx, store, `UPDATE paths SET observation_inventory_id = NULL WHERE path = ''`); err != nil {
		t.Errorf("inventory obs with NULL inventory_id refused: %v", err)
	}
	if err := acceptedThenUndone(ctx, store, `UPDATE paths SET observation_source = 'live', observation_inventory_id = NULL, subtree_size_bytes = 1 WHERE path = ''`); err == nil {
		t.Errorf("live obs with non-null stamp and NULL inventory_id was accepted")
	}

	// Each change is refused for the missing size alone: with a size, the
	// same change is accepted.
	// The kinds of a Bucket are for a path of one.
	addTestBucket(t, store, storage.BucketRecord{ID: extid.Payload{2}, Slug: "archive", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "archive", Options: map[string]string{"region": "region-1"}, CreatedAt: observedAt, UpdatedAt: observedAt})
	bucketRoot := `observation_coverage = 'full', observation_source = 'inventory', observed_at = 0, current_through_at = 0, subtree_file_count = 2, observation_version_stamp_sha256 = X'` + strings.Repeat("aa", 32) + `', `
	filesystem, bucket := `(SELECT storage_pk FROM storages WHERE kind <> 'bucket')`, `(SELECT storage_pk FROM storages WHERE kind = 'bucket')`
	for _, change := range []struct{ storage, set string }{
		{filesystem, `observation_source = 'live', observation_version_stamp_sha256 = NULL, observation_inventory_id = NULL`},
		{bucket, bucketRoot + `observed_kind = 'prefix'`},
		{bucket, bucketRoot + `observed_kind = 'object_and_prefix', entry_size_bytes = 1`},
	} {
		if _, err := store.db.ExecContext(ctx, `UPDATE paths SET `+change.set+` WHERE path = '' AND storage_pk = `+change.storage); err == nil {
			t.Errorf("schema accepted %s with no size", change.set)
		}
		if err := acceptedThenUndone(ctx, store, `UPDATE paths SET `+change.set+`, subtree_size_bytes = 1 WHERE path = '' AND storage_pk = `+change.storage); err != nil {
			t.Errorf("schema refused %s with a size: %v", change.set, err)
		}
	}

	// A prefix with no known size is accepted when observation_details carries
	// subtree_unsized_file_count > 0.
	if err := acceptedThenUndone(ctx, store, `UPDATE paths SET `+bucketRoot+`observed_kind = 'prefix', observation_details = '{"subtree_unsized_file_count":2}' WHERE path = '' AND storage_pk = `+bucket); err != nil {
		t.Errorf("schema refused prefix with subtree_unsized_file_count > 0: %v", err)
	}
}

func acceptedThenUndone(ctx context.Context, store *Store, statement string) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, statement)
	return err
}

// TestLeftOutCountsRoundTrip writes observation_details (LeftOut, exclusions,
// FromReport, UnreadEntriesOnly) and inventory LeftOut, and reads them back.
// An unobserved path cannot carry observation_details.
func TestLeftOutCountsRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	leftOut := storage.LeftOut{UnsizedFiles: 1, UnmeasuredEntries: 4}
	stats := &storage.StatsRecord{Count: 2, SizeBytes: new(int64(5)), AllocatedBytes: new(int64(8192)), LeftOut: leftOut}
	observedAt := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	unread := int64(3)
	publishObservation(t, store, id, "", storage.ObservationRecord{
		Source:                storage.ObservationSourceInventory,
		InventoryID:           &extid.Payload{9},
		Run:                   strings.Repeat("a", 64),
		Kind:                  observation.KindDirectory,
		Coverage:              observation.CoverageTruncated,
		Stats:                 stats,
		ObservedAt:            observedAt,
		FromReport:            true,
		UnreadEntriesOnly:     &unread,
		PermissionDeniedCount: 2,
	})
	stored, err := store.GetRegisteredPath(ctx, id.Owner(), "")
	if err != nil || stored.Observation == nil || stored.Observation.Stats == nil {
		t.Fatalf("read root = (%+v, %v)", stored, err)
	}
	gotObs := stored.Observation
	if got := gotObs.Stats.LeftOut; got != leftOut {
		t.Fatalf("root left out = %+v, want %+v", got, leftOut)
	}
	if !gotObs.FromReport || gotObs.UnreadEntriesOnly == nil || *gotObs.UnreadEntriesOnly != 3 || gotObs.PermissionDeniedCount != 2 {
		t.Fatalf("root observation details = %+v", gotObs)
	}
	wantThrough := storage.ComputeCurrentThrough(observedAt, true)
	if !gotObs.CurrentThrough().Equal(wantThrough) {
		t.Fatalf("root current_through = %v, want %v", gotObs.CurrentThrough(), wantThrough)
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

	// An unobserved path refuses non-null observation_details.
	if _, err := store.db.ExecContext(ctx, `INSERT INTO paths (storage_pk, path, updated_at, registered_at)
		SELECT storage_pk, 'plain', updated_at, registered_at FROM paths WHERE path = ''`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE paths SET observation_details = '{"from_report":true}' WHERE path = 'plain'`); err == nil {
		t.Errorf("schema kept observation_details on unobserved path")
	}
}

// TestOptionCAttributesFacetsAndStorageAttributes tests v0.5 Option C
// invariants end-to-end: scalar/set exclusion, singleton set preservation,
// empty-string add refusal, non-canonical numeric query (@score:1.50),
// prefix globs, --facet, CountAttributeKeys array_count, --sort @key on sets,
// and storages.attributes persistence.
func TestOptionCAttributesFacetsAndStorageAttributes(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	// 1. Storage container attributes on Filesystem and Bucket.
	fsID := testFilesystem(t, store)
	updatedFS, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &fsID}, now, func(res storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		res.Attributes = map[string]storage.AttributeValue{
			"storage_kind": "scratch",
			"tier":         json.Number("2"),
			"topics":       []string{"genomics", "imaging"},
		}
		return res, nil
	}, storage.UpdateStorageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if updatedFS.Attributes["storage_kind"] != "scratch" || updatedFS.Attributes["tier"] != json.Number("2") {
		t.Fatalf("updated filesystem attributes = %#v", updatedFS.Attributes)
	}
	if got, ok := updatedFS.Attributes["topics"].([]string); !ok || !slices.Equal(got, []string{"genomics", "imaging"}) {
		t.Fatalf("updated filesystem topics = %#v", updatedFS.Attributes["topics"])
	}
	// Root "" path attributes remain independent of storage attributes.
	rootPath, err := store.GetRegisteredPath(ctx, fsID.Owner(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rootPath.Attributes) != 0 {
		t.Fatalf("root path attributes = %#v, want empty (independent of storage attributes)", rootPath.Attributes)
	}

	// 2. Option C path attributes: scalars, sets, singleton sets, mutations.
	registerTestPath(t, store, fsID, "a", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{
			"score":  1.5,
			"labels": []string{"zeta", "alpha"},
			"cached": true,
			"code":   137,
			"empty":  "",
		},
	}, now)
	registerTestPath(t, store, fsID, "b", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{
			"score":  "1.50",
			"labels": "alpha",
			"cached": "true",
			"code":   "137",
			"tag":    "geology",
		},
	}, now)
	registerTestPath(t, store, fsID, "c", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{
			"score":  "1.5",
			"labels": []string{"beta"},
			"tag":    "geometry",
		},
	}, now)

	// Refusal: AddAttributes on empty string scalar "", number, or bool.
	for _, key := range []string{"empty", "score", "cached"} {
		res, err := store.ApplyRegistrations(ctx, fsID, []storage.RegistrationWrite{{
			Path:  "a",
			Input: storage.RegisterPathInput{AddAttributes: map[string][]string{key: {"x"}}},
		}}, now)
		if err != nil {
			t.Fatalf("ApplyRegistrations(%s): %v", key, err)
		}
		var apiErr *apierr.Error
		if !errors.As(res[0].Err, &apiErr) || apiErr.Code() != apierr.CodeInvalidRequest {
			t.Fatalf("AddAttributes on %q = %v, want INVALID_REQUEST", key, res[0].Err)
		}
	}

	// Remove one member from ["alpha", "zeta"] -> singleton set ["alpha"] (stays []string!).
	res, err := store.ApplyRegistrations(ctx, fsID, []storage.RegistrationWrite{{
		Path:  "a",
		Input: storage.RegisterPathInput{RemoveAttributeValues: map[string][]string{"labels": {"zeta"}}},
	}}, now)
	if err != nil || res[0].Err != nil {
		t.Fatalf("RemoveAttributeValues = (%+v, %v)", res, err)
	}
	gotA, err := store.GetRegisteredPath(ctx, fsID.Owner(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if set, ok := gotA.Attributes["labels"].([]string); !ok || !slices.Equal(set, []string{"alpha"}) {
		t.Fatalf("singleton set after removal = %#v (%T), want []string{\"alpha\"}", gotA.Attributes["labels"], gotA.Attributes["labels"])
	}

	// Restore "zeta" on "a" for sort & facet tests.
	if _, err := store.ApplyRegistrationsAtomically(ctx, fsID, []storage.RegistrationWrite{{
		Path:  "a",
		Input: storage.RegisterPathInput{AddAttributes: map[string][]string{"labels": {"zeta"}}},
	}}, now); err != nil {
		t.Fatal(err)
	}

	// Invariant: NO (path_pk, key) has both kind = 'm' and kind <> 'm'.
	var mixed int
	if err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM (
		SELECT path_pk, key FROM path_attributes
		GROUP BY path_pk, key
		HAVING sum(kind = 'm') > 0 AND sum(kind <> 'm') > 0
	)`).Scan(&mixed); err != nil {
		t.Fatal(err)
	}
	if mixed != 0 {
		t.Fatalf("found %d (path_pk, key) pairs with mixed scalar and set rows", mixed)
	}

	// 3. Query tests: non-canonical numeric @score:1.50, quoted @code:"137",
	// unquoted @cached:true, prefix glob @tag:geo*, negation -@labels:beta.
	queryPaths := func(q string) []string {
		t.Helper()
		parsed, err := pathquery.Parse(q, now)
		if err != nil {
			t.Fatalf("parse %q: %v", q, err)
		}
		out, err := store.QueryPaths(ctx, storage.PathQuery{
			Filter: storage.PathFilter{StorageIDs: []extid.StorageID{fsID}, Condition: parsed.Condition},
			Limit:  20,
		})
		if err != nil {
			t.Fatalf("query %q: %v", q, err)
		}
		var paths []string
		for _, rec := range out.Records {
			paths = append(paths, rec.Path)
		}
		return paths
	}
	if got := queryPaths(`@score:1.50`); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("@score:1.50 = %v, want [a b]", got)
	}
	if got := queryPaths(`@code:"137"`); !slices.Equal(got, []string{"b"}) {
		t.Errorf(`@code:"137" = %v, want [b]`, got)
	}
	if got := queryPaths(`@code:137`); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("@code:137 = %v, want [a b]", got)
	}
	if got := queryPaths(`@cached:true`); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("@cached:true = %v, want [a b]", got)
	}
	if got := queryPaths(`@tag:geo*`); !slices.Equal(got, []string{"b", "c"}) {
		t.Errorf("@tag:geo* = %v, want [b c]", got)
	}
	if got := queryPaths(`-@labels:beta`); !slices.Equal(got, []string{"", "a", "b"}) {
		t.Errorf("-@labels:beta = %v, want [\"\" a b]", got)
	}

	// 4. --facet and ListAttributeKeys (array_count).
	resQuery, err := store.QueryPaths(ctx, storage.PathQuery{
		Filter:            storage.PathFilter{StorageIDs: []extid.StorageID{fsID}},
		SkipItems:         true,
		ListAttributeKeys: true,
		IncludeFacets:     true,
		Facets:            []string{"labels", "code", "cached", "missing"},
		FacetLimit:        2,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Check CountAttributeKeys: labels has 3 distinct paths (2 arrays, 1 scalar string).
	var foundLabels bool
	for _, kc := range resQuery.AttributeKeys {
		if kc.Key == "labels" {
			foundLabels = true
			if kc.PathCount != 3 || kc.ArrayCount != 2 || kc.StringCount != 1 || kc.NumberCount != 0 {
				t.Errorf("AttributeKeyCount(labels) = %+v, want PathCount=3 ArrayCount=2 StringCount=1 NumberCount=0", kc)
			}
		}
	}
	if !foundLabels {
		t.Error("AttributeKeys missing 'labels'")
	}

	// Check Facets order, typed separation, overlapping set counts, and truncation.
	if len(resQuery.Facets) != 4 {
		t.Fatalf("len(Facets) = %d, want 4", len(resQuery.Facets))
	}
	// "labels": "alpha" -> 2 (a set + b scalar), "beta" -> 1 (c), "zeta" -> 1 (a) => truncated at limit 2!
	labelsFacet := resQuery.Facets[0]
	if labelsFacet.Key != "labels" || !labelsFacet.Truncated || len(labelsFacet.Buckets) != 2 ||
		labelsFacet.Buckets[0].Value != "alpha" || labelsFacet.Buckets[0].PathCount != 2 ||
		labelsFacet.Buckets[1].Value != "beta" || labelsFacet.Buckets[1].PathCount != 1 {
		t.Errorf("labels facet = %+v", labelsFacet)
	}
	// "code": number 137 (count 1) and string "137" (count 1) stay separate, number < string!
	codeFacet := resQuery.Facets[1]
	if codeFacet.Key != "code" || codeFacet.Truncated || len(codeFacet.Buckets) != 2 ||
		codeFacet.Buckets[0].Value != json.Number("137") || codeFacet.Buckets[0].PathCount != 1 ||
		codeFacet.Buckets[1].Value != "137" || codeFacet.Buckets[1].PathCount != 1 {
		t.Errorf("code facet = %+v", codeFacet)
	}
	// "cached": string "true" (count 1) and bool true (count 1) stay separate, string < bool!
	cachedFacet := resQuery.Facets[2]
	if cachedFacet.Key != "cached" || cachedFacet.Truncated || len(cachedFacet.Buckets) != 2 ||
		cachedFacet.Buckets[0].Value != "true" || cachedFacet.Buckets[0].PathCount != 1 ||
		cachedFacet.Buckets[1].Value != true || cachedFacet.Buckets[1].PathCount != 1 {
		t.Errorf("cached facet = %+v", cachedFacet)
	}
	// "missing": empty buckets, not truncated.
	missingFacet := resQuery.Facets[3]
	if missingFacet.Key != "missing" || missingFacet.Truncated || len(missingFacet.Buckets) != 0 {
		t.Errorf("missing facet = %+v", missingFacet)
	}

	// 5. --sort @labels DESC: "a" has ["alpha","zeta"] so its sort key is
	// min(value) = "alpha" even descending! Thus "c" ("beta") comes BEFORE
	// "a" ("alpha") and "b" ("alpha"), with null "" last.
	sortedDesc, err := store.QueryPaths(ctx, storage.PathQuery{
		Filter:    storage.PathFilter{StorageIDs: []extid.StorageID{fsID}, Descending: true},
		SortField: storage.PathQuerySortAttribute,
		SortKey:   "labels",
		Limit:     10,
	})
	if err != nil {
		t.Fatal(err)
	}
	var gotOrder []string
	for _, rec := range sortedDesc.Records {
		gotOrder = append(gotOrder, rec.Path)
	}
	if !slices.Equal(gotOrder, []string{"c", "a", "b", ""}) {
		t.Errorf("sort @labels DESC = %v, want [c a b \"\"]", gotOrder)
	}
}

// TestAttributeAtomicRangeAndNegation verifies Option C SQL compilation for
// atomic single-member inclusive ranges (Lower..Upper tested on one
// path_attributes row) and path-level NOT EXISTS negation (matching paths
// without the attribute key as well), including 700 negated prefix globs.
func TestAttributeAtomicRangeAndNegation(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	id := testFilesystem(t, store)

	// Root "" has no attributes (missing "k" and "n").
	registerTestPath(t, store, id, "straddle", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"k": []string{"a", "z"}, "n": json.Number("10")},
	}, now)
	registerTestPath(t, store, id, "inside", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"k": []string{"a", "m", "z"}, "n": json.Number("3")},
	}, now)
	registerTestPath(t, store, id, "scalar-in", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"k": "c", "n": json.Number("1")},
	}, now)
	registerTestPath(t, store, id, "scalar-out", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"k": "v", "n": json.Number("5")},
	}, now)
	registerTestPath(t, store, id, "no-k", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"other": "x"},
	}, now)

	runQuery := func(q string) []string {
		t.Helper()
		parsed, err := pathquery.Parse(q, now)
		if err != nil {
			t.Fatalf("parse %q: %v", q, err)
		}
		if storage.UnselectedCondition(parsed.Condition) != nil {
			t.Errorf("%q was not pushed wholly into SQL", q)
		}
		res, err := store.QueryPaths(ctx, storage.PathQuery{
			Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}, Condition: parsed.Condition},
			Limit:  50,
		})
		if err != nil {
			t.Fatalf("query %q: %v", q, err)
		}
		got := make([]string, len(res.Records))
		for i, rec := range res.Records {
			got[i] = rec.Path
		}
		slices.Sort(got)
		return got
	}

	for _, tc := range []struct {
		query string
		want  []string
	}{
		// Straddling ["a", "z"] must NOT match @k:b..y; ["a", "m", "z"] MUST match.
		{`@k:b..y`, []string{"inside", "scalar-in", "scalar-out"}},
		// Negated atomic range matches straddling ["a", "z"] AND paths missing k ("" and "no-k").
		{`-@k:b..y`, []string{"", "no-k", "straddle"}},
		// Path-level value negation matches paths missing k as well as non-matching values.
		{`-@k:v`, []string{"", "inside", "no-k", "scalar-in", "straddle"}},
		// Path-level presence negation matches only paths missing k.
		{`-@k:*`, []string{"", "no-k"}},
		// Numeric atomic range and negation.
		{`@n:1..5`, []string{"inside", "scalar-in", "scalar-out"}},
		{`-@n:1..5`, []string{"", "no-k", "straddle"}},
		// Negated comparison.
		{`-@n:>5`, []string{"", "inside", "no-k", "scalar-in", "scalar-out"}},
		// Negated glob matching "m" in ["a","m","z"] and "c" in scalar-in.
		{`-@k:m*,c*`, []string{"", "no-k", "scalar-out", "straddle"}},
		// Impossible attribute globs containing U+0000 match nothing positively
		// and every path negatively (SQLite GLOB must not truncate at NUL).
		{"@k:*\x00suffix", []string{}},
		{"-@k:*\x00suffix", []string{"", "inside", "no-k", "scalar-in", "scalar-out", "straddle"}},
		{"@k:m*\x00suffix", []string{}},
		{"-@k:m*\x00suffix", []string{"", "inside", "no-k", "scalar-in", "scalar-out", "straddle"}},
	} {
		got := runQuery(tc.query)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s = %q, want %q", tc.query, got, tc.want)
		}
	}

	// 700 negated prefix globs must stay in one NOT EXISTS without hitting SQLITE_MAX_COMPOUND_SELECT.
	negGlobs := make([]string, 0, 700)
	for i := range 699 {
		negGlobs = append(negGlobs, fmt.Sprintf("q%d*", i))
	}
	negGlobs = append(negGlobs, "m*")
	gotMany := runQuery("-@k:" + strings.Join(negGlobs, ","))
	if want := []string{"", "no-k", "scalar-in", "scalar-out", "straddle"}; !slices.Equal(gotMany, want) {
		t.Errorf("700 negated prefix globs = %q, want %q", gotMany, want)
	}
}

// TestAttributeScalarSetExclusionAcrossMutations exercises every Option C
// attribute write mutation (set scalar, set string-set, add promoting scalar
// to set, add appending to set, remove down to singleton set, remove last
// member deleting key, replace set with scalar, clear key) and verifies after
// every step that no (path_pk, key) ever has both kind = 'm' and kind <> 'm'.
func TestAttributeScalarSetExclusionAcrossMutations(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	id := testFilesystem(t, store)

	assertNoMixed := func(step string) {
		t.Helper()
		var mixed int
		err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM (
  SELECT path_pk, key
  FROM path_attributes
  GROUP BY path_pk, key
  HAVING sum(CASE WHEN kind = 'm' THEN 1 ELSE 0 END) > 0
     AND sum(CASE WHEN kind <> 'm' THEN 1 ELSE 0 END) > 0
)`).Scan(&mixed)
		if err != nil {
			t.Fatalf("%s: mixed check failed: %v", step, err)
		}
		if mixed != 0 {
			t.Fatalf("%s: found %d (path_pk, key) pairs mixing scalar and set rows", step, mixed)
		}
	}

	apply := func(step string, input storage.RegisterPathInput, want map[string]storage.AttributeValue) {
		t.Helper()
		registerTestPath(t, store, id, "p", input, now)
		assertNoMixed(step)
		rec, err := store.GetRegisteredPath(ctx, id.Owner(), "p")
		if err != nil {
			t.Fatalf("%s: GetRegisteredPath: %v", step, err)
		}
		gotJSON, _ := json.Marshal(rec.Attributes)
		wantJSON, _ := json.Marshal(want)
		if string(gotJSON) != string(wantJSON) {
			t.Fatalf("%s: attributes = %s, want %s", step, gotJSON, wantJSON)
		}
	}

	// 1. Set scalar string.
	apply("set scalar", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"k": "alpha"},
	}, map[string]storage.AttributeValue{"k": "alpha"})

	// 2. Add promotes scalar string to string-set.
	apply("promote scalar to set", storage.RegisterPathInput{
		AddAttributes: map[string][]string{"k": {"beta"}},
	}, map[string]storage.AttributeValue{"k": []string{"alpha", "beta"}})

	// 3. Add appends to existing set (with dedup + sort).
	apply("add to set", storage.RegisterPathInput{
		AddAttributes: map[string][]string{"k": {"gamma", "alpha"}},
	}, map[string]storage.AttributeValue{"k": []string{"alpha", "beta", "gamma"}})

	// 4. Remove down to singleton set (stays kind='m', not collapsed to scalar).
	apply("remove to singleton", storage.RegisterPathInput{
		RemoveAttributeValues: map[string][]string{"k": {"alpha", "gamma"}},
	}, map[string]storage.AttributeValue{"k": []string{"beta"}})
	if kinds := queryLines(t, store.db, "SELECT kind FROM path_attributes WHERE key = 'k'"); !slices.Equal(kinds, []string{"m"}) {
		t.Fatalf("singleton set kind = %q, want [m]", kinds)
	}

	// 5. Remove last member deletes the key completely.
	apply("remove last member", storage.RegisterPathInput{
		RemoveAttributeValues: map[string][]string{"k": {"beta"}},
	}, map[string]storage.AttributeValue{})

	// 6. Set string-set directly.
	apply("set string-set", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"k": []string{"z", "a"}},
	}, map[string]storage.AttributeValue{"k": []string{"a", "z"}})

	// 7. Replace string-set with scalar number.
	apply("replace set with number", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"k": json.Number("42")},
	}, map[string]storage.AttributeValue{"k": json.Number("42")})

	// 8. Replace scalar number with scalar bool.
	apply("replace number with bool", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"k": true},
	}, map[string]storage.AttributeValue{"k": true})

	// 9. Replace scalar bool with string-set.
	apply("replace bool with set", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"k": []string{"one"}},
	}, map[string]storage.AttributeValue{"k": []string{"one"}})

	// 10. Clear key deletes all rows for k.
	apply("clear key", storage.RegisterPathInput{
		RemoveAttributes: []string{"k"},
	}, map[string]storage.AttributeValue{})
}

// TestARepeatedRemoteFilesystemAddReturnsItsInventory adds a remote
// Filesystem again when it has an inventory in use, and gets its inventory ID
// and handle.
func TestARepeatedRemoteFilesystemAddReturnsItsInventory(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	now := storedTime(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))

	hdfsID := extid.Payload{2, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 1}
	slugAnalytics := "analytics"
	t1 := time.Date(2026, 12, 28, 12, 1, 0, 0, time.UTC)
	added, created, err := store.AddRemoteFilesystem(ctx, storage.RemoteFilesystemAddition{
		Record: storage.FilesystemRecord{
			ID:                 hdfsID,
			Slug:               &slugAnalytics,
			LiveListing:        false,
			InventoryRetention: storage.RetentionTwo,
			Remote: &storage.RemoteFilesystemBinding{
				Protocol: "hdfs",
				URI:      "hdfs://analytics",
				Reader:   storage.ReaderServer,
			},
			CreatedAt: t1,
			UpdatedAt: t1,
		},
	})
	if err != nil || !created || added.Filesystem == nil || !added.Filesystem.IsRemote() {
		t.Fatalf("AddRemoteFilesystem = (%+v, %v, %v)", added, created, err)
	}

	// Attach an inventory handle to the remote filesystem.
	invID := extid.Payload{2, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 5}
	manifest := strings.Repeat("b", 64)
	var storagePK int64
	if err := store.db.QueryRowContext(ctx, `SELECT storage_pk FROM storages WHERE storage_id = ?`, hdfsID[:]).Scan(&storagePK); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		`INSERT INTO inventories (inventory_pk, inventory_id, storage_pk, status, created_at, finished_at, published_at, ownership, location, manifest_sha256, coverage, file_count, observed_from, observed_at, origin) VALUES (1, ?1, ?2, 'completed', ?3, ?3, ?3, 'external', 'file:///tmp/hdfs-inv', ?4, 'full', 0, ?3, ?3, 'imported')`,
		invID[:], storagePK, now, storedDigest(manifest),
	); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		`INSERT INTO inventory_selections (storage_pk, inventory_pk, manifest_sha256, put_in_use_at) VALUES (?, 1, ?, ?)`,
		storagePK, storedDigest(manifest), now,
	); err != nil {
		t.Fatal(err)
	}

	// Repeating AddRemoteFilesystem must return both InventoryID and InventoryHandle.
	t2 := time.Date(2026, 12, 28, 12, 2, 0, 0, time.UTC)
	again, createdAgain, err := store.AddRemoteFilesystem(ctx, storage.RemoteFilesystemAddition{
		Record: storage.FilesystemRecord{
			ID:                 extid.Payload{2, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 9},
			Slug:               &slugAnalytics,
			LiveListing:        false,
			InventoryRetention: storage.RetentionTwo,
			Remote: &storage.RemoteFilesystemBinding{
				Protocol: "hdfs",
				URI:      "hdfs://analytics",
				Reader:   storage.ReaderServer,
			},
			CreatedAt: t2,
			UpdatedAt: t2,
		},
	})
	if err != nil || createdAgain {
		t.Fatalf("repeat AddRemoteFilesystem = (%+v, %v, %v)", again, createdAgain, err)
	}
	if again.Filesystem == nil || again.Filesystem.InventoryID == nil || *again.Filesystem.InventoryID != invID {
		t.Fatalf("repeat Filesystem.InventoryID = %v, want %v", again.Filesystem, invID)
	}
	if again.InventoryHandle == nil || again.InventoryHandle.InventoryID == nil || *again.InventoryHandle.InventoryID != invID || again.InventoryHandle.ManifestSHA256 != manifest {
		t.Fatalf("repeat InventoryHandle = %+v, want inventory %v with manifest %s", again.InventoryHandle, invID, manifest)
	}
}
