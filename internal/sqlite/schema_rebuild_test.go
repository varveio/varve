// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/varveio/varve/internal/sqlite/migrations"
	"github.com/varveio/varve/internal/storage"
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
	statement(fmt.Sprintf("INSERT INTO %[1]s_new (%[2]s) SELECT %[2]s FROM %[1]s", table, columns))
	statement(fmt.Sprintf("DELETE FROM sqlite_sequence WHERE name = '%s_new'", table))
	statement(fmt.Sprintf("INSERT INTO sqlite_sequence (name, seq) SELECT '%[1]s_new', seq FROM sqlite_sequence WHERE name = '%[1]s'", table))
	statement("DROP TABLE " + table)
	statement(fmt.Sprintf("ALTER TABLE %[1]s_new RENAME TO %[1]s", table))
	for _, text := range slices.Concat(indexes, bodies) {
		statement(text)
	}
	statement("CREATE TEMP TABLE broken_foreign_keys (found INTEGER CHECK (found = 0))")
	statement("INSERT INTO broken_foreign_keys SELECT count(*) FROM pragma_foreign_key_check")
	statement("DROP TABLE broken_foreign_keys")
	statement(fmt.Sprintf("INSERT INTO goose_db_version (version_id, is_applied) VALUES (%d, 1)", version))
	statement("COMMIT")
	statement("PRAGMA foreign_keys = ON")

	return migration.String()
}

// childRows counts what hangs on the paths of a record.
const childRows = `SELECT 'paths ' || count(*) FROM paths
UNION ALL SELECT 'tags ' || count(*) FROM path_tags
UNION ALL SELECT 'attributes ' || count(*) FROM path_attributes
UNION ALL SELECT 'rules ' || count(*) FROM path_pattern_rules
UNION ALL SELECT 'sequence ' || seq FROM sqlite_sequence WHERE name = 'paths'
UNION ALL SELECT 'generation ' || registration_generation FROM storage_resources`

// TestRebuildKeepsChildren rebuilds paths by the recipe in
// docs/internals/record.md: every child row, the highest path_pk ever used
// and the registration generation stay, the triggers work again, and the
// migration is not applied twice though goose did not write its own row.
func TestRebuildKeepsChildren(t *testing.T) {
	store := testStore(t)
	db := store.db
	id := testFilesystem(t, store)
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	for _, path := range []string{"runs", "runs/1", "gone"} {
		registerTestPath(t, store, id, path, storage.RegisterPathInput{
			Tags:       map[string]string{"owner": "ana", "stage": "raw"},
			Attributes: map[string]storage.AttributeValue{"n": 1.5, "s": "x"},
		}, now)
	}
	execAll(t, db,
		"INSERT INTO path_pattern_rules (path_pk, rules_format, rules) SELECT path_pk, 1, X'007B7D' FROM paths WHERE path = 'runs'",
		"DELETE FROM paths WHERE path = 'gone'",
	)
	want := queryLines(t, db, childRows)

	baseline, err := migrations.Files.ReadFile("00001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	rebuild := rebuildMigration(t, db, latestSchemaVersion+1, "paths", func(table string) string {
		return strings.Replace(table, "path_pk INTEGER", "added TEXT NOT NULL DEFAULT 'new',\n  path_pk INTEGER", 1)
	})
	files := fstest.MapFS{
		"00001_schema.sql":  {Data: baseline},
		"00002_rebuild.sql": {Data: []byte(rebuild)},
	}
	migrateWith(t, db, files)

	if got := queryLines(t, db, childRows); !slices.Equal(got, want) {
		t.Errorf("after the rebuild: %q, want %q", got, want)
	}
	if got := queryLines(t, db, "SELECT DISTINCT added FROM paths"); !slices.Equal(got, []string{"new"}) {
		t.Errorf("the new column holds %q", got)
	}
	assertPragma(t, db, "foreign_keys", "1")
	registerTestPath(t, store, id, "runs/2", storage.RegisterPathInput{}, now)
	execAll(t, db, "DELETE FROM paths WHERE path = 'runs'")
	if got := queryLines(t, db, "SELECT count(*) || '' FROM path_tags JOIN paths USING (path_pk) WHERE path = 'runs'"); !slices.Equal(got, []string{"0"}) {
		t.Errorf("a deleted path keeps %q tags", got)
	}

	// goose writes its row after the migration commits; without it, the row
	// the migration wrote is enough.
	execAll(t, db, "DELETE FROM goose_db_version WHERE id = (SELECT max(id) FROM goose_db_version)")
	migrateWith(t, db, files)
	if got := queryLines(t, db, "SELECT count(*) || '' FROM goose_db_version WHERE version_id = 2"); !slices.Equal(got, []string{"1"}) {
		t.Errorf("the rebuild has %q version rows, want the one it wrote", got)
	}
}
