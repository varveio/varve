// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// replaceable has the tables whose rows a write may replace, and why.
var replaceable = map[string]string{
	"inventory_selections":      "the value of its storage: which inventory it has in use",
	"path_tags":                 "the value of a key of its path",
	"path_attributes":           "a value of a key of its path",
	"path_storage_class_totals": "the totals of a storage class of its path",
	"path_profiles":             "the profile of its path",
	"path_pattern_rules":        "the rules of its path",
}

// replaceRows are written beside ruleRows, so that each table has two rows or
// more of every kind, and each unique index a row in it.
var replaceRows = []string{
	insertRow("machines", newMachine, "machine_pk = 51", "slug = 'spare1'"),
	insertRow("machines", newMachine, "machine_pk = 52", "slug = 'spare2'"),
	insertRow("storages", newDisk, "storage_pk = 51", "filesystem_uri = 'file:///spare1'", "slug = 'disk1'", `boot_volume_group = '{"root":"/","firmlinks":[]}'`),
	insertRow("storages", newDisk, "storage_pk = 52", "filesystem_uri = 'file:///'", "machine_pk = 2"),
	insertRow("storages", newDisk, "storage_pk = 53", "filesystem_uri = 'file:///spare3'"),
	insertRow("storages", newRemote, "storage_pk = 54", "filesystem_uri = 'hdfs://nn/spare'", "slug = 'remote1'"),
	insertRow("storages", newBucket, "storage_pk = 55", "slug = 'bucket1'"),
	insertRow("inventories", newListed, "inventory_pk = 51", "storage_pk = 54"),
	insertRow("paths", newPath, "path_pk = 51", "path = 'spare1'"),
	insertRow("paths", newPath, "path_pk = 52", "path = 'spare2'"),
	"INSERT INTO path_tags (path_pk, key, value) VALUES (51, 'owner', 'ana'), (52, 'owner', 'dana')",
	insertRow("path_storage_class_totals", newClass, "path_pk = 51"),
	insertRow("path_storage_class_totals", newClass, "path_pk = 52"),
	insertRow("path_profiles", newProfile, "path_pk = 51"),
	insertRow("path_profiles", newProfile, "path_pk = 52"),
	insertRow("path_pattern_rules", newRules, "path_pk = 51"),
	insertRow("path_pattern_rules", newRules, "path_pk = 52"),
}

// fresh gives each column of a unique index a value that no row has, for a
// copy of a row that meets another in one index alone.
var fresh = map[string]map[string]string{
	"machines":       {"machine_pk": "NULL", "machine_id": "randomblob(12)", "slug": "'fresh'"},
	"cloud_accounts": {"cloud_account_pk": "NULL", "cloud_account_id": "randomblob(12)", "slug": "'fresh'", "provider_account_id": "'fresh'"},
	"storages": {
		"storage_pk": "NULL", "storage_id": "randomblob(12)", "slug": "'fresh'", "boot_volume_group": "NULL",
		"filesystem_uri": "CASE kind WHEN 'machine_filesystem' THEN 'file:///fresh' WHEN 'remote_filesystem' THEN 'hdfs://nn/fresh' END",
		"bucket_name":    "CASE kind WHEN 'bucket' THEN 'fresh' END",
	},
	"inventories": {
		"inventory_pk": "NULL", "inventory_id": "randomblob(12)", "commit_key": "iif(commit_key IS NULL, NULL, randomblob(32))",
		"location": "iif(location IS NULL, NULL, '/fresh')", "storage_pk": "iif(finished_at IS NULL, 55, storage_pk)",
	},
	"paths": {"path_pk": "NULL", "path": "'fresh'"},
}

// alsoKept has the columns, beside those of an index, that put a row in it.
var alsoKept = map[string][]string{"storages_machine_root_idx": {"filesystem_uri", "boot_volume_group"}}

// tableKey is a table and its primary key.
type tableKey struct {
	name    string
	columns []string
	rowid   bool
}

// TestNoWriteReplacesARow tries, for every table of the schema, each way a
// write can take another row's place: an UPDATE OR REPLACE of the integer
// primary key by each of its names, and an INSERT and an UPDATE OR REPLACE
// that meet a row in one unique index. A trigger refuses it, and no row of
// any table is gone. A table of replaceable loses the one row replaced.
func TestNoWriteReplacesARow(t *testing.T) {
	store := ruleStore(t)
	execAll(t, store.db, replaceRows...)
	tables := keyedTables(t, store)
	for name := range replaceable {
		if !slices.ContainsFunc(tables, func(table tableKey) bool { return table.name == name }) {
			t.Errorf("replaceable names %s, which is no table", name)
		}
	}

	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			if _, exempt := replaceable[table.name]; exempt {
				testReplaceableRow(t, store, tables, table)
				return
			}
			if table.rowid {
				for _, pair := range rowPairs(t, store, table.name) {
					for _, alias := range []string{table.columns[0], "rowid", "_rowid_", "oid"} {
						requireNotReplaced(t, store, tables, fmt.Sprintf("UPDATE OR REPLACE %s SET %s = %d WHERE rowid = %d", table.name, alias, pair[1], pair[0]))
					}
				}
			}
			if table.name == "record_machine" {
				requireNotReplaced(t, store, tables, "INSERT OR REPLACE INTO record_machine SELECT 1, 2")
				return
			}

			indexes := uniqueIndexColumns(t, store, table)
			for _, name := range slices.Sorted(maps.Keys(indexes)) {
				columns := slices.Concat(indexes[name], alsoKept[name])
				if name == foreignKeyIndex {
					// It begins with the primary key.
					columns = indexes["the primary key"]
				}
				met := 0
				for _, key := range queryLines(t, store.db, "SELECT CAST(rowid AS TEXT) FROM "+table.name) {
					if !inIndex(t, store, table.name, name, key) {
						continue
					}
					met++
					requireNotReplaced(t, store, tables, copyRow(t, store, table.name, key, columns))
				}
				if met == 0 {
					t.Errorf("no row is in %s", name)
				}

				refused := 0
				for _, pair := range rowPairs(t, store, table.name) {
					list := strings.Join(columns, ", ")
					statement := fmt.Sprintf("UPDATE OR REPLACE %[1]s SET (%[2]s) = (SELECT %[2]s FROM %[1]s WHERE rowid = %[3]d) WHERE rowid = %[4]d", table.name, list, pair[1], pair[0])
					if err := keepsEveryRow(t, store, tables, statement, nil); byTrigger(err) {
						refused++
					}
				}
				if refused == 0 {
					t.Errorf("no UPDATE OR REPLACE by %s is refused by a trigger", name)
				}
			}

			// The same copies are written when no index holds their like.
			for _, key := range queryLines(t, store.db, "SELECT CAST(rowid AS TEXT) FROM "+table.name) {
				if err := acceptedThenUndone(t.Context(), store, copyRow(t, store, table.name, key, nil)); err != nil {
					t.Errorf("a copy of the row %s with every key its own = %v, want it written", key, err)
				}
			}
		})
	}
}

// copyRow is an INSERT OR REPLACE of the row with this rowid, with a value of
// its own in each column of a unique index but kept.
func copyRow(t *testing.T, store *Store, table, key string, kept []string) string {
	t.Helper()
	columns := queryLines(t, store.db, "SELECT name FROM pragma_table_info('"+table+"') ORDER BY cid")
	values := slices.Clone(columns)
	for i, column := range columns {
		if own, unique := fresh[table][column]; unique && !slices.Contains(kept, column) {
			values[i] = own
		}
	}
	return fmt.Sprintf("INSERT OR REPLACE INTO %[1]s (%[2]s) SELECT %[3]s FROM %[1]s WHERE rowid = %[4]s", table, strings.Join(columns, ", "), strings.Join(values, ", "), key)
}

// testReplaceableRow replaces a row of a table that takes it, in each way, and
// requires that the row's own table alone loses one: nothing hangs on it.
func testReplaceableRow(t *testing.T, store *Store, tables []tableKey, table tableKey) {
	t.Helper()
	key := strings.Join(table.columns, ", ")
	statements := []string{fmt.Sprintf("INSERT OR REPLACE INTO %[1]s SELECT * FROM %[1]s", table.name)}
	if table.rowid {
		for _, pair := range rowPairs(t, store, table.name) {
			for _, alias := range []string{table.columns[0], "rowid", "_rowid_", "oid"} {
				statements = append(statements, fmt.Sprintf("UPDATE OR REPLACE %s SET %s = %d WHERE rowid = %d", table.name, alias, pair[1], pair[0]))
			}
		}
	} else {
		statements = append(statements, fmt.Sprintf("UPDATE OR REPLACE %[1]s SET (%[2]s) = (SELECT %[2]s FROM %[1]s ORDER BY %[2]s LIMIT 1) WHERE (%[2]s) = (SELECT %[2]s FROM %[1]s ORDER BY %[3]s DESC LIMIT 1)", table.name, key, strings.Join(table.columns, " DESC, ")))
	}
	for _, statement := range statements {
		_ = keepsEveryRow(t, store, tables, statement, map[string]int{table.name: 1})
	}
}

// requireNotReplaced runs statement, which a trigger refuses.
func requireNotReplaced(t *testing.T, store *Store, tables []tableKey, statement string) {
	t.Helper()
	if err := keepsEveryRow(t, store, tables, statement, nil); !byTrigger(err) {
		t.Errorf("%s = %v, want a trigger to refuse it", statement, err)
	}
}

// byTrigger says that a trigger refused a write.
func byTrigger(err error) bool {
	failure, ok := errors.AsType[*sqlite.Error](err)
	return ok && failure.Code() == sqlite3.SQLITE_CONSTRAINT_TRIGGER
}

// keepsEveryRow runs statement, requires that no table then has lost more rows
// than mayLose has for it, and undoes it.
func keepsEveryRow(t *testing.T, store *Store, tables []tableKey, statement string, mayLose map[string]int) error {
	t.Helper()
	tx, err := store.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	keys := func() map[string][]string {
		found := map[string][]string{}
		for _, table := range tables {
			rows, err := tx.Query("SELECT concat_ws('|', " + strings.Join(table.columns, ", ") + ") FROM " + table.name)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var key string
				if err := rows.Scan(&key); err != nil {
					t.Fatal(err)
				}
				found[table.name] = append(found[table.name], key)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				t.Fatal(err)
			}
		}
		return found
	}
	before := keys()
	_, failure := tx.Exec(statement)
	after := keys()
	for name, rows := range before {
		// The count too: a row that takes a key leaves its own.
		if lost := len(rows) - len(after[name]); lost > mayLose[name] {
			t.Errorf("%s: %s lost %d rows", statement, name, lost)
		}
		if mayLose[name] > 0 {
			continue
		}
		for _, key := range rows {
			if !slices.Contains(after[name], key) {
				t.Errorf("%s: %s lost the row %s", statement, name, key)
			}
		}
	}
	return failure
}

// keyedTables are the tables of the schema, each with its primary key.
func keyedTables(t *testing.T, store *Store) []tableKey {
	t.Helper()
	var tables []tableKey
	for _, name := range slices.Sorted(maps.Keys(schemaObjects(t, store, "table"))) {
		if name == versionTable {
			continue
		}
		columns := queryLines(t, store.db, "SELECT name FROM pragma_table_info('"+name+"') WHERE pk > 0 ORDER BY pk")
		if len(columns) == 0 {
			t.Errorf("%s has no primary key", name)
			continue
		}
		withoutRowid := queryLines(t, store.db, "SELECT CAST(wr AS TEXT) FROM pragma_table_list WHERE schema = 'main' AND name = '"+name+"'")
		tables = append(tables, tableKey{name: name, columns: columns, rowid: withoutRowid[0] == "0"})
	}
	return tables
}

// uniqueIndexColumns are the columns of each unique index of table, and of its
// primary key.
func uniqueIndexColumns(t *testing.T, store *Store, table tableKey) map[string][]string {
	t.Helper()
	indexes := map[string][]string{"the primary key": table.columns}
	for _, name := range queryLines(t, store.db, `SELECT name FROM pragma_index_list('`+table.name+`') WHERE "unique" = 1`) {
		indexes[name] = queryLines(t, store.db, "SELECT name FROM pragma_index_info('"+name+"') ORDER BY seqno")
	}
	return indexes
}

// inIndex says whether the row with this rowid can meet another in the index:
// it fits its condition and has no NULL in its columns.
func inIndex(t *testing.T, store *Store, table, index, key string) bool {
	t.Helper()
	if index == "the primary key" {
		return true
	}
	condition := "1"
	if _, where, partial := strings.Cut(schemaObjects(t, store, "index")[index], "WHERE "); partial {
		condition = where
	}
	for _, column := range queryLines(t, store.db, "SELECT name FROM pragma_index_info('"+index+"')") {
		condition = "(" + condition + ") AND " + column + " IS NOT NULL"
	}
	return len(queryLines(t, store.db, "SELECT 'in' FROM "+table+" WHERE rowid = "+key+" AND "+condition)) == 1
}

// rowPairs are the rowids of every two rows of table, in both orders.
func rowPairs(t *testing.T, store *Store, table string) [][2]int {
	t.Helper()
	rows, err := store.db.Query("SELECT a.rowid, b.rowid FROM " + table + " AS a, " + table + " AS b WHERE a.rowid <> b.rowid")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var pairs [][2]int
	for rows.Next() {
		var pair [2]int
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, pair)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return pairs
}
