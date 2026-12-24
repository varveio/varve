// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3/database"
	"github.com/varveio/varve/internal/apierr"
)

// recordOpen is one of the two ways the production path opens a record.
type recordOpen struct {
	name string
	open func(ctx context.Context, path string) (*Store, error)
}

var recordOpens = []recordOpen{
	{name: "Open", open: Open},
	{name: "OpenRead", open: func(ctx context.Context, path string) (*Store, error) {
		store, exists, err := OpenRead(ctx, path)
		if err == nil && !exists {
			return nil, os.ErrNotExist
		}
		return store, err
	}},
}

// TestOpenRecoversAFirstOpenCutShort leaves each state a first open can
// leave behind when its process dies before the schema is committed, and
// opens it as the production path does.
func TestOpenRecoversAFirstOpenCutShort(t *testing.T) {
	interrupted := []struct {
		name  string
		leave func(t *testing.T, path string)
	}{
		{name: "empty file", leave: leaveEmptyFile},
		{name: "database with no tables", leave: leaveDatabaseWithNoTables},
		{name: "version table without schema", leave: leaveVersionTableOnly},
		{name: "lock file of a dead process", leave: leaveLockFile},
		{name: "empty write-ahead files beside an empty file", leave: leaveEmptyWriteAheadFiles},
		{name: "write-ahead log holding the version table", leave: leaveWriteAheadLog},
	}

	want := schemaOf(t, freshRecord(t))
	for _, state := range interrupted {
		for _, opening := range recordOpens {
			t.Run(state.name+"/"+opening.name, func(t *testing.T) {
				ctx := context.Background()
				path := filepath.Join(t.TempDir(), "home", "varve.db")
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				state.leave(t, path)

				for attempt := 1; attempt <= 2; attempt++ {
					store, err := opening.open(ctx, path)
					if err != nil {
						t.Fatalf("open %d: %v", attempt, err)
					}
					if err := store.Close(); err != nil {
						t.Fatal(err)
					}
					if got := schemaOf(t, path); !reflect.DeepEqual(got, want) {
						t.Fatalf("schema after open %d = %v, want %v", attempt, got, want)
					}
					assertSchemaVersion(t, path, latestSchemaVersion)
				}
			})
		}
	}
}

// TestOpenRefusesADatabaseItCannotRecover covers files that are not a first
// open cut short: each is refused and left byte for byte as it was.
func TestOpenRefusesADatabaseItCannotRecover(t *testing.T) {
	refused := []struct {
		name      string
		leave     func(t *testing.T, path string)
		refusal   string
		namesFile bool
		sidecar   string
	}{
		{name: "not a SQLite database", leave: leaveTextFile, refusal: "is not a readable Varve record; set VARVE_HOME to another record folder", namesFile: true},
		{name: "damaged record", leave: leaveDamagedRecord, refusal: "may be damaged. To restore the record from a backup, see https://varve.io/docs/guide/restore", namesFile: true},
		{name: "unrelated table named goose_db_version", leave: leaveUnrelatedVersionTable, refusal: "Set VARVE_HOME", namesFile: true},
		{name: "tables without a version table", leave: leaveTablesWithoutVersion, refusal: "is not a record this binary can open", namesFile: true},
		{name: "version 0 beside tables", leave: leaveTablesAtVersionZero, refusal: "is not a record this binary can open", namesFile: true},
		{name: "empty version table", leave: leaveEmptyVersionTable, refusal: "is not a record this binary can open", namesFile: true},
		{name: "version table holding only an unapplied row", leave: leaveUnappliedVersionOnly, refusal: "is not a record this binary can open", namesFile: true},
		{name: "unapplied version 1 beside the zero row", leave: leaveUnappliedVersionBesideZero, refusal: "is not a record this binary can open", namesFile: true},
		{name: "sequence table left by a dropped table", leave: leaveSequenceTableOnly, refusal: "is not a record this binary can open", namesFile: true},
		{name: "trigger on the version table", leave: leaveVersionTableWithTrigger, refusal: "is not a record this binary can open", namesFile: true},
		{name: "view named as the version table", leave: leaveVersionView, refusal: "is not a record this binary can open", namesFile: true},
		{name: "version table with another column", leave: leaveVersionTableWithExtraColumn, refusal: "is not a record this binary can open", namesFile: true},
		{name: "sequence row goose does not leave", leave: leaveEditedSequence, refusal: "is not a record this binary can open", namesFile: true},
		{name: "foreign table in WAL", leave: leaveForeignWAL, refusal: "is not a record this binary can open", namesFile: true, sidecar: "-wal"},
		{name: "version 999 in WAL", leave: leaveNewerWAL, refusal: "schema version 999 is newer than supported", namesFile: true, sidecar: "-wal"},
		{name: "foreign file with hot journal", leave: leaveHotJournal, refusal: "is accessible and writable", sidecar: "-journal"},
	}

	for _, state := range refused {
		for _, opening := range recordOpens {
			t.Run(state.name+"/"+opening.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "varve.db")
				state.leave(t, path)
				files := []string{path}
				// Both read-only validation paths update bytes in the copied -shm index today.
				if state.sidecar != "" {
					files = append(files, path+state.sidecar)
				}
				before := make(map[string][]byte)
				for _, file := range files {
					before[file] = readFixtureFile(t, file)
				}

				store, err := opening.open(context.Background(), path)
				if err == nil || store != nil || !strings.Contains(err.Error(), state.refusal) {
					t.Errorf("open = (%v, %v), want refusal %q", store, err, state.refusal)
				}
				if store != nil {
					defer store.Close()
				}
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable {
					t.Errorf("open error = %v, want UNAVAILABLE", err)
				}
				if state.namesFile && err != nil && !strings.Contains(err.Error(), path) {
					t.Errorf("refusal %q does not name %s", err, path)
				}

				for _, file := range files {
					after, err := os.ReadFile(file)
					if err != nil {
						t.Error(err)
					} else if !bytes.Equal(before[file], after) {
						t.Errorf("refusal changed %s", filepath.Base(file))
					}
				}
			})
		}
	}
}

func TestOpenWithHeldWriter(t *testing.T) {
	path := freshRecord(t)
	writer := rawDatabase(t, path)
	defer writer.Close()

	tx, err := writer.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE goose_db_version SET version_id = version_id WHERE version_id = 0"); err != nil {
		t.Fatal(err)
	}

	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open with writer held: %v", err)
	}
	defer store.Close()
}

func TestOpenReadMigratesEmptyFileAndReturnsReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	leaveEmptyFile(t, path)

	store, exists, err := OpenRead(context.Background(), path)
	if err != nil || !exists || store == nil {
		t.Fatalf("OpenRead = (%v, %v, %v), want an existing record", store, exists, err)
	}
	defer store.Close()

	if got, want := schemaOf(t, path), schemaOf(t, freshRecord(t)); !reflect.DeepEqual(got, want) {
		t.Fatalf("migrated schema = %v, want %v", got, want)
	}
	assertSchemaVersion(t, path, latestSchemaVersion)
	if _, err := store.db.Exec("CREATE TABLE writable_probe (id INTEGER)"); err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("write through OpenRead = %v, want readonly refusal", err)
	}
}

// TestOpenFindsAVersionTableSpelledInCapitals opens a current record whose
// version table is named in capitals, which SQLite resolves as it resolves
// goose_db_version.
func TestOpenFindsAVersionTableSpelledInCapitals(t *testing.T) {
	for _, opening := range recordOpens {
		t.Run(opening.name, func(t *testing.T) {
			path := freshRecord(t)
			db := rollbackDatabase(t, path)
			execAll(t, db,
				"ALTER TABLE goose_db_version RENAME TO goose_db_version_renamed",
				"ALTER TABLE goose_db_version_renamed RENAME TO GOOSE_DB_VERSION",
			)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			for attempt := 1; attempt <= 2; attempt++ {
				store, err := opening.open(context.Background(), path)
				if err != nil {
					t.Fatalf("open %d: %v", attempt, err)
				}
				if err := store.Close(); err != nil {
					t.Fatal(err)
				}
				assertSchemaVersion(t, path, latestSchemaVersion)
			}
		})
	}
}

func leaveEmptyFile(t *testing.T, path string) {
	t.Helper()

	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func leaveDatabaseWithNoTables(t *testing.T, path string) {
	t.Helper()

	db := rawDatabase(t, path)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		t.Fatalf("database with no tables = (%v, %v), want a SQLite header", info, err)
	}
}

// leaveVersionTableOnly commits goose's version table and its zero row, the
// first of the two transactions a first open runs, and stops.
func leaveVersionTableOnly(t *testing.T, path string) {
	t.Helper()

	db := rawDatabase(t, path)
	leaveVersionTable(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func leaveLockFile(t *testing.T, path string) {
	t.Helper()

	leaveEmptyFile(t, path)
	if err := os.WriteFile(path+".migrate.lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func leaveEmptyWriteAheadFiles(t *testing.T, path string) {
	t.Helper()

	for _, suffix := range []string{"", "-wal", "-shm"} {
		leaveEmptyFile(t, path+suffix)
	}
}

// leaveWriteAheadLog copies the files of a database whose connection is still
// open, as a process that died holding it leaves them: the version table is
// committed to the -wal file and not checkpointed into the database.
func leaveWriteAheadLog(t *testing.T, path string) {
	t.Helper()

	source := filepath.Join(t.TempDir(), "varve.db")
	db := rawDatabase(t, source)
	defer db.Close()
	leaveVersionTable(t, db)

	copyLiveWAL(t, source, path)
}

func leaveForeignWAL(t *testing.T, path string) {
	t.Helper()

	source := filepath.Join(t.TempDir(), "varve.db")
	db := rawDatabase(t, source)
	defer db.Close()
	execAll(t, db, "CREATE TABLE notes (body TEXT)")
	copyLiveWAL(t, source, path)
}

func leaveNewerWAL(t *testing.T, path string) {
	t.Helper()

	source := freshRecord(t)
	db := rawDatabase(t, source)
	defer db.Close()
	execAll(t, db, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (999, 1)")
	copyLiveWAL(t, source, path)
}

func leaveHotJournal(t *testing.T, path string) {
	t.Helper()

	source := filepath.Join(t.TempDir(), "varve.db")
	db := rollbackDatabase(t, source)
	defer db.Close()
	// Spill dirty pages before copying the still-uncommitted transaction.
	execAll(t, db,
		"PRAGMA cache_size = 5",
		"CREATE TABLE notes (body BLOB)",
		"INSERT INTO notes VALUES (zeroblob(131072))",
		"BEGIN IMMEDIATE",
		"UPDATE notes SET body = randomblob(131072)",
	)
	copyFixtureFiles(t, source, path, "", "-journal")
}

func readFixtureFile(t *testing.T, path string) []byte {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func copyFixtureFiles(t *testing.T, source, path string, suffixes ...string) {
	t.Helper()

	for _, suffix := range suffixes {
		if err := os.WriteFile(path+suffix, readFixtureFile(t, source+suffix), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func copyLiveWAL(t *testing.T, source, path string) {
	t.Helper()

	copyFixtureFiles(t, source, path, "", "-wal", "-shm")
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("write-ahead log = (%v, %v), want committed frames", info, err)
	}
}

func leaveDamagedRecord(t *testing.T, path string) {
	t.Helper()
	data := readFixtureFile(t, freshRecord(t))
	data[100] = 0xff // Invalid b-tree page type on the first page, past the database header.
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func leaveTextFile(t *testing.T, path string) {
	t.Helper()

	if err := os.WriteFile(path, bytes.Repeat([]byte("not a database\n"), 100), 0o600); err != nil {
		t.Fatal(err)
	}
}

func leaveUnrelatedVersionTable(t *testing.T, path string) {
	t.Helper()
	runForeignStatements(t, path, "CREATE TABLE goose_db_version (name TEXT)")
}

func leaveTablesWithoutVersion(t *testing.T, path string) {
	t.Helper()

	db := rawDatabase(t, path)
	if _, err := db.Exec("CREATE TABLE machines (name TEXT); INSERT INTO machines VALUES ('work')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func leaveTablesAtVersionZero(t *testing.T, path string) {
	t.Helper()

	leaveTablesWithoutVersion(t, path)
	db := rawDatabase(t, path)
	leaveVersionTable(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// The fixtures below are in rollback-journal mode, so a writable open that
// switches the file to write-ahead logging changes its bytes.

func leaveEmptyVersionTable(t *testing.T, path string) {
	t.Helper()

	db := rollbackDatabase(t, path)
	execAll(t, db, gooseVersionTable)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func leaveUnappliedVersionOnly(t *testing.T, path string) {
	t.Helper()

	db := rollbackDatabase(t, path)
	execAll(t, db,
		gooseVersionTable,
		"INSERT INTO goose_db_version (version_id, is_applied) VALUES (1, 0)",
	)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func leaveUnappliedVersionBesideZero(t *testing.T, path string) {
	t.Helper()

	db := rollbackDatabase(t, path)
	execAll(t, db,
		gooseVersionTable,
		"INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1)",
		"INSERT INTO goose_db_version (version_id, is_applied) VALUES (1, 0)",
	)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func leaveSequenceTableOnly(t *testing.T, path string) {
	t.Helper()

	db := rollbackDatabase(t, path)
	execAll(t, db,
		"CREATE TABLE notes (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT)",
		"INSERT INTO notes (body) VALUES ('work')",
		"DROP TABLE notes",
	)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func leaveVersionTableWithTrigger(t *testing.T, path string) {
	t.Helper()

	db := rollbackDatabase(t, path)
	execAll(t, db,
		gooseVersionTable,
		"INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1)",
		"CREATE TRIGGER refuse_versions BEFORE INSERT ON goose_db_version BEGIN SELECT RAISE(ABORT, 'refused'); END",
	)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func leaveVersionView(t *testing.T, path string) {
	t.Helper()

	db := rollbackDatabase(t, path)
	execAll(t, db, "CREATE VIEW goose_db_version AS SELECT 0 AS version_id, 1 AS is_applied")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func leaveVersionTableWithExtraColumn(t *testing.T, path string) {
	t.Helper()

	db := rollbackDatabase(t, path)
	execAll(t, db,
		strings.Replace(gooseVersionTable, "tstamp TIMESTAMP", "notes TEXT,\n\ttstamp TIMESTAMP", 1),
		"INSERT INTO goose_db_version (version_id, is_applied, notes) VALUES (0, 1, 'work')",
	)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func leaveEditedSequence(t *testing.T, path string) {
	t.Helper()

	db := rollbackDatabase(t, path)
	execAll(t, db,
		gooseVersionTable,
		"INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1)",
		"UPDATE sqlite_sequence SET seq = 42",
	)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// gooseVersionTable is the version table as the pinned goose creates it.
const gooseVersionTable = `CREATE TABLE goose_db_version (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	version_id INTEGER NOT NULL,
	is_applied INTEGER NOT NULL,
	tstamp TIMESTAMP DEFAULT (datetime('now'))
)`

func execAll(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()

	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
}

// rollbackDatabase opens path in SQLite's default rollback-journal mode.
func rollbackDatabase(t *testing.T, path string) *sql.DB {
	t.Helper()

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	return db
}

func leaveVersionTable(t *testing.T, db *sql.DB) {
	t.Helper()

	store, err := database.NewStore(database.DialectSQLite3, "goose_db_version")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.CreateVersionTable(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := store.Insert(ctx, db, database.InsertRequest{Version: 0}); err != nil {
		t.Fatal(err)
	}
}

// rawDatabase opens path in WAL mode without creating the record schema.
func rawDatabase(t *testing.T, path string) *sql.DB {
	t.Helper()

	db, err := openDatabase(context.Background(), writableDataSourceName(path, "rwc")+"&_pragma=journal_mode(WAL)", "database")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func freshRecord(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "varve.db")
	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// schemaOf lists every object of the database's schema with its statement.
func schemaOf(t *testing.T, path string) []string {
	t.Helper()

	db, err := sql.Open("sqlite", readDataSourceName(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	rows, err := db.Query("SELECT type || ' ' || name || ' ' || coalesce(sql, '') FROM sqlite_schema ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var objects []string
	for rows.Next() {
		var object string
		if err := rows.Scan(&object); err != nil {
			t.Fatal(err)
		}
		objects = append(objects, object)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return objects
}

// TestOpenReadOnlyRefusesARecordItWouldMigrate opens an empty file, which
// OpenRead would migrate: OpenReadOnly refuses it, leaves it empty and
// takes no migration lock. A record of the schema version before the
// current one is refused too, as written by an earlier Varve, and left at
// its version. A current record opens, for reading only.
func TestOpenReadOnlyRefusesARecordItWouldMigrate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	leaveEmptyFile(t, path)

	store, exists, err := OpenReadOnly(context.Background(), path)
	if err == nil || !exists || store != nil {
		t.Fatalf("OpenReadOnly = (%v, %v, %v), want a refusal of version 0", store, exists, err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("record after refusal = %v, %v; want it empty", info, err)
	}
	if _, err := os.Lstat(path + ".migrate.lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("migration lock = %v, want none", err)
	}

	earlier, db := versionOneRecord(t)
	migrateTo(t, db, latestSchemaVersion-1)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, exists, err = OpenReadOnly(context.Background(), earlier)
	if store != nil {
		_ = store.Close()
	}
	if err == nil || !exists || store != nil || !strings.Contains(err.Error(), "written by an earlier Varve") {
		t.Fatalf("OpenReadOnly of a record one schema version behind = (%v, %v, %v), want a refusal naming an earlier Varve", store, exists, err)
	}
	assertSchemaVersion(t, earlier, latestSchemaVersion-1)

	current := freshRecord(t)
	store, exists, err = OpenReadOnly(context.Background(), current)
	if err != nil || !exists {
		t.Fatalf("OpenReadOnly of a current record = (%v, %v, %v)", store, exists, err)
	}
	defer store.Close()
	if _, err := store.db.Exec("CREATE TABLE writable_probe (id INTEGER)"); err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("write through OpenReadOnly = %v, want readonly refusal", err)
	}
}

// TestOpenReadOnlySaysWhatARecordNeeds opens read-only an empty record,
// which no open has finished, and a record whose folder it cannot write
// and that has no -wal or -shm file beside it: each refusal says why in
// terms of a read-only open.
func TestOpenReadOnlySaysWhatARecordNeeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	leaveEmptyFile(t, path)
	store, _, err := OpenReadOnly(context.Background(), path)
	if store != nil {
		t.Cleanup(func() { _ = store.Close() })
	}
	if err == nil || !strings.Contains(err.Error(), "no open has finished") {
		t.Errorf("OpenReadOnly of an empty record = %v, want it to say no open has finished it", err)
	}

	path = freshRecord(t)
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s beside a closed record: %v, want none", filepath.Base(path)+suffix, err)
		}
	}
	denyCreatingFiles(t, filepath.Dir(path))
	store, _, err = OpenReadOnly(context.Background(), path)
	if store != nil {
		// Close before the folder is removed: Windows removes no open file.
		t.Cleanup(func() { _ = store.Close() })
	}
	if err == nil || !strings.Contains(err.Error(), "varve.db-wal and varve.db-shm") {
		t.Errorf("OpenReadOnly in a folder it cannot write = %v, want it to name the files a read-only open needs", err)
	}
}

// denyCreatingFiles makes folder one that no file can be created in, until
// the test ends. On Unix it removes the folder's write permission, which
// does not stop root, so the test is skipped as root. Mode bits do nothing
// to a Windows folder: there an entry of its access list denies everyone
// adding a file, and leaves reading and traversal as they were.
func denyCreatingFiles(t *testing.T, folder string) {
	t.Helper()

	if runtime.GOOS != "windows" {
		skipAsRoot(t)
		if err := os.Chmod(folder, 0o500); err != nil {
			t.Fatal(err)
		}
	} else {
		if output, err := exec.Command("icacls", folder, "/deny", everyone+":(WD)").CombinedOutput(); err != nil {
			t.Fatalf("icacls: %v: %s", err, output)
		}
	}
	t.Cleanup(func() { _ = allowCreatingFiles(folder) })

	probe, err := os.OpenFile(filepath.Join(folder, "write-probe"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		probe.Close()
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("creating a file in the denied folder = %v, want permission denied", err)
	}
}

// allowCreatingFiles undoes denyCreatingFiles by the means it used: on
// Windows a change of mode leaves the denying entry in place.
func allowCreatingFiles(folder string) error {
	if runtime.GOOS != "windows" {
		return os.Chmod(folder, 0o700)
	}
	if output, err := exec.Command("icacls", folder, "/remove:d", everyone).CombinedOutput(); err != nil {
		return fmt.Errorf("icacls: %w: %s", err, output)
	}
	return nil
}

// everyone is the well-known SID of every account, as icacls takes it.
const everyone = "*S-1-1-0"

// TestOpenReadOnlyReadsAtOnce holds one read transaction of a read-only
// store open and begins another: a slow read holds no other read.
func TestOpenReadOnlyReadsAtOnce(t *testing.T) {
	store, _, err := OpenReadOnly(t.Context(), freshRecord(t))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	held, err := store.db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Rollback() }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	other, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("a second read while one is open = %v", err)
	}
	_ = other.Rollback()
}

// TestDataVersionChangesWithEachCommitOfAnotherConnection reads the
// data_version of a read-only store while another store writes the
// record: it changes with a commit, and not with a read. A store that
// writes reads none.
func TestDataVersionChangesWithEachCommitOfAnotherConnection(t *testing.T) {
	path := freshRecord(t)
	writer, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	reader, _, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	version := func() int64 {
		t.Helper()
		v, err := reader.DataVersion(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	first := version()
	if _, err := reader.db.ExecContext(t.Context(), "SELECT count(*) FROM paths"); err != nil {
		t.Fatal(err)
	}
	if again := version(); again != first {
		t.Fatalf("data_version %d after a read, want %d", again, first)
	}
	if _, err := writer.db.ExecContext(t.Context(), "CREATE TABLE probe_commit (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if after := version(); after == first {
		t.Error("data_version did not change after another connection committed")
	}
	if _, err := writer.DataVersion(t.Context()); err == nil {
		t.Error("a store that writes read its data_version")
	}
}
