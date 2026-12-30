// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
	"github.com/varveio/varve/internal/sqlite/migrations"
)

// migratedDatabase is a new database file on a connection as an open makes
// it, after goose applied every migration of files.
func migratedDatabase(t *testing.T, files fs.FS) *sql.DB {
	t.Helper()

	path := filepath.Join(t.TempDir(), "varve.db")
	db, err := openDatabase(t.Context(), writableDataSourceName(path, "rwc"), "database")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	migrateWith(t, db, files)
	return db
}

func migrateWith(t *testing.T, db *sql.DB, files fs.FS) {
	t.Helper()

	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// rebuildMigration is the migration that docs/internals/record.md tells how
// to write, for table: its statements are those of db's schema, and changed
// gives the new table's.
func rebuildMigration(t *testing.T, db *sql.DB, version int, table string, changed func(string) string) string {
	t.Helper()

	created := queryLines(t, db, fmt.Sprintf("SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = '%s'", table))
	indexes := queryLines(t, db, fmt.Sprintf("SELECT sql FROM sqlite_schema WHERE type = 'index' AND tbl_name = '%s' AND sql IS NOT NULL ORDER BY name", table))
	triggers := queryLines(t, db, fmt.Sprintf("SELECT name FROM sqlite_schema WHERE type = 'trigger' AND sql LIKE '%%%s%%' ORDER BY name", table))
	bodies := queryLines(t, db, fmt.Sprintf("SELECT sql FROM sqlite_schema WHERE type = 'trigger' AND sql LIKE '%%%s%%' ORDER BY name", table))
	// Without the generated columns.
	columns := strings.Join(queryLines(t, db, fmt.Sprintf("SELECT name FROM pragma_table_info('%s') ORDER BY cid", table)), ", ")
	if len(created) != 1 || len(triggers) == 0 {
		t.Fatalf("%s has %d statements and %d triggers", table, len(created), len(triggers))
	}

	var migration strings.Builder
	statement := func(text string) {
		migration.WriteString("-- +goose StatementBegin\n" + text + ";\n-- +goose StatementEnd\n\n")
	}
	migration.WriteString("-- +goose NO TRANSACTION\n-- +goose Up\n\n")
	statement("PRAGMA foreign_keys = OFF")
	statement("BEGIN IMMEDIATE")
	for _, name := range triggers {
		statement("DROP TRIGGER " + name)
	}
	statement(changed(strings.Replace(created[0], "CREATE TABLE "+table+" ", "CREATE TABLE "+table+"_new ", 1)))
	statement(fmt.Sprintf("INSERT OR ROLLBACK INTO %[1]s_new (%[2]s) SELECT %[2]s FROM %[1]s", table, columns))
	if strings.Contains(created[0], "AUTOINCREMENT") {
		statement(fmt.Sprintf("DELETE FROM sqlite_sequence WHERE name = '%s_new'", table))
		statement(fmt.Sprintf("INSERT INTO sqlite_sequence (name, seq) SELECT '%[1]s_new', seq FROM sqlite_sequence WHERE name = '%[1]s'", table))
	}
	statement("DROP TABLE " + table)
	statement(fmt.Sprintf("ALTER TABLE %[1]s_new RENAME TO %[1]s", table))
	for _, text := range slices.Concat(indexes, bodies) {
		statement(text)
	}
	statement("CREATE TEMP TABLE broken_foreign_keys (found INTEGER CHECK (found = 0))")
	statement("INSERT OR ROLLBACK INTO broken_foreign_keys SELECT count(*) FROM pragma_foreign_key_check")
	statement("DROP TABLE broken_foreign_keys")
	statement(fmt.Sprintf("INSERT INTO goose_db_version (version_id, is_applied) VALUES (%d, 1)", version))
	statement(`CREATE TEMP TRIGGER version_written_once BEFORE INSERT ON main.goose_db_version
WHEN EXISTS (SELECT 1 FROM main.goose_db_version WHERE version_id = NEW.version_id)
BEGIN
  SELECT RAISE(IGNORE);
END`)
	statement("COMMIT")
	statement("PRAGMA foreign_keys = ON")

	return migration.String()
}

// keptRows is what a rebuild of any table keeps.
const keptRows = `SELECT 'storage ' || storage_pk || ' ' || slug || ' ' || resource_kind || ' ' || registration_generation FROM storages
UNION ALL SELECT 'inventory ' || storage_pk || ' ' || inventory_pk FROM inventories
UNION ALL SELECT 'in use ' || storage_pk || ' ' || inventory_pk FROM inventory_selections
UNION ALL SELECT 'path ' || path_pk || ' ' || path FROM paths
UNION ALL SELECT 'tags ' || count(*) FROM path_tags
UNION ALL SELECT 'attributes ' || count(*) FROM path_attributes
UNION ALL SELECT 'rules ' || count(*) FROM path_pattern_rules
UNION ALL SELECT 'sequence ' || seq FROM sqlite_sequence WHERE name = 'paths'
UNION ALL SELECT 'version ' || version_id FROM goose_db_version WHERE version_id > 1
ORDER BY 1`

// rebuildRecord is a record with rows in every table that hangs on a storage,
// and the files that rebuild table in it, with the column added.
func rebuildRecord(t *testing.T, table string) (*Store, fs.FS) {
	t.Helper()

	store := ruleStore(t)
	execAll(t, store.db,
		"INSERT INTO path_tags (path_pk, key, value) VALUES (3, 'owner', 'ana'), (3, 'stage', 'raw')",
		"INSERT INTO path_pattern_rules (path_pk, rules_format, rules) VALUES (3, 1, X'007B7D')",
		"INSERT INTO paths (path_pk, storage_pk, path, registered_at, updated_at) VALUES (90, 1, 'gone', 0, 0)",
		"DELETE FROM paths WHERE path = 'gone'",
	)
	baseline, err := migrations.Files.ReadFile("00001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	rebuild := rebuildMigration(t, store.db, latestSchemaVersion+1, table, func(created string) string {
		first := regexp.MustCompile(`\n  \w+_pk INTEGER`).FindString(created)
		return strings.Replace(created, first, "\n  added TEXT NOT NULL DEFAULT 'new',"+first, 1)
	})
	return store, fstest.MapFS{
		"00001_schema.sql":  {Data: baseline},
		"00002_rebuild.sql": {Data: []byte(rebuild)},
	}
}

// TestRebuildKeepsChildren rebuilds each table that others refer to by the
// recipe in docs/internals/record.md: every child row, the highest path_pk
// ever used and the registration generation stay, the triggers work again,
// and the version is written once, by the migration itself.
func TestRebuildKeepsChildren(t *testing.T) {
	for _, table := range []string{"paths", "storages", "inventories", "machines", "cloud_accounts"} {
		t.Run(table, func(t *testing.T) {
			store, files := rebuildRecord(t, table)
			want := append(queryLines(t, store.db, keptRows), "version 2")
			objects := queryLines(t, store.db, "SELECT type || ' ' || name FROM sqlite_schema ORDER BY 1")
			migrateWith(t, store.db, files)

			if got := queryLines(t, store.db, keptRows); !slices.Equal(got, want) {
				t.Errorf("after the rebuild: %q, want %q", got, want)
			}
			if got := queryLines(t, store.db, "SELECT type || ' ' || name FROM sqlite_schema ORDER BY 1"); !slices.Equal(got, objects) {
				t.Errorf("the schema has %q, want %q", got, objects)
			}
			if got := queryLines(t, store.db, "SELECT DISTINCT added FROM "+table); !slices.Equal(got, []string{"new"}) {
				t.Errorf("the new column holds %q", got)
			}
			assertPragma(t, store.db, "foreign_keys", "1")
			for _, name := range slices.Sorted(maps.Keys(refusingTriggers)) {
				if err := acceptedThenUndone(t.Context(), store, refusingTriggers[name][0]); err == nil {
					t.Errorf("%s refuses nothing after the rebuild", name)
				}
			}
			execAll(t, store.db, "DELETE FROM paths WHERE path_pk = 3")
			if got := queryLines(t, store.db, "SELECT count(*) || '' FROM path_tags WHERE path_pk = 3"); !slices.Equal(got, []string{"0"}) {
				t.Errorf("a deleted path keeps %q tags", got)
			}
			migrateWith(t, store.db, files)
		})
	}
}

// TestRebuildThatFailsChangesNothing rebuilds paths by the recipe in a record
// with a broken reference, and storages into a table that refuses a row:
// each stops, and leaves no transaction open, the record as it was and the
// version unwritten.
func TestRebuildThatFailsChangesNothing(t *testing.T) {
	for name, test := range map[string]struct {
		table  string
		before []string
		change func(string) string
	}{
		"a broken reference": {
			table:  "paths",
			before: []string{"PRAGMA foreign_keys = OFF", "INSERT INTO path_tags (path_pk, key, value) VALUES (77, 'owner', 'ana')", "PRAGMA foreign_keys = ON"},
			change: func(rebuild string) string { return rebuild },
		},
		"a row the new table refuses": {
			table: "storages",
			change: func(rebuild string) string {
				return strings.Replace(rebuild, "DEFAULT 'new'", "DEFAULT 'new' CHECK (slug <> 'lake')", 1)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			store, files := rebuildRecord(t, test.table)
			rebuild := files.(fstest.MapFS)["00002_rebuild.sql"]
			rebuild.Data = []byte(test.change(string(rebuild.Data)))
			execAll(t, store.db, test.before...)
			want := queryLines(t, store.db, keptRows)
			schema := queryLines(t, store.db, "SELECT sql FROM sqlite_schema WHERE sql IS NOT NULL ORDER BY name")

			provider, err := goose.NewProvider(goose.DialectSQLite3, store.db, files)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := provider.Up(t.Context()); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
				t.Fatalf("migrate = %v, want a CHECK that failed", err)
			}
			// Fails inside a transaction.
			execAll(t, store.db, "BEGIN", "ROLLBACK")
			if got := queryLines(t, store.db, keptRows); !slices.Equal(got, want) {
				t.Errorf("after the failure: %q, want %q", got, want)
			}
			if got := queryLines(t, store.db, "SELECT sql FROM sqlite_schema WHERE sql IS NOT NULL ORDER BY name"); !slices.Equal(got, schema) {
				t.Errorf("the schema changed to %q", got)
			}
		})
	}
}
