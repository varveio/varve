// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpenRefusesForeignApplicationIDUnchanged opens databases that another
// application has stamped and checks that the open refuses them before it
// switches their journal to WAL.
func TestOpenRefusesForeignApplicationIDUnchanged(t *testing.T) {
	tests := []struct {
		name       string
		statements []string
	}{
		{
			name: "applied version 1",
			statements: []string{
				"CREATE TABLE invoices (id INTEGER PRIMARY KEY, total INTEGER)",
				"CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY, version_id INTEGER, is_applied INTEGER, tstamp TEXT)",
				"INSERT INTO goose_db_version VALUES (1, 1, 1, 'now')",
				"PRAGMA application_id = 42",
			},
		},
		{
			name: "no tables",
			statements: []string{
				"PRAGMA application_id = 42",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "varve.db")
			runForeignStatements(t, path, test.statements...)

			store, err := Open(t.Context(), path)
			if err == nil {
				_ = store.Close()
				t.Fatal("Open succeeded on a foreign database")
			}
			if !strings.Contains(err.Error(), "is not a record this binary can open") {
				t.Errorf("Open error = %v, want the not-a-record refusal", err)
			}

			var mode string
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			// Inline: sqlc cannot express a PRAGMA.
			if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
				t.Fatal(err)
			}
			if mode != "delete" {
				t.Errorf("journal_mode after the refusal = %q, want delete", mode)
			}
		})
	}
}

// TestOpenRefusesForeignWALDatabaseUntouched opens copies of live foreign
// WAL databases, whose header carries no application ID, and checks that
// the refusal leaves the database, -wal and -shm files byte-identical: one
// stamped only in its -wal file, and one stamped with nothing that holds an
// applied goose version.
func TestOpenRefusesForeignWALDatabaseUntouched(t *testing.T) {
	tests := []struct {
		name       string
		statements []string
		want       string
	}{
		{
			name: "stamped in the log",
			statements: []string{
				"CREATE TABLE invoices (id INTEGER PRIMARY KEY, total INTEGER)",
				"INSERT INTO invoices VALUES (1, 100)",
				"PRAGMA application_id = 42",
			},
			want: "carries application ID 42, not varve's, so it is not a record this binary can open",
		},
		{
			name: "unstamped at applied version 1",
			statements: []string{
				"CREATE TABLE invoices (id INTEGER PRIMARY KEY, total INTEGER)",
				"CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))",
				"INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1), (1, 1)",
			},
			want: "carries application ID 0, not varve's, so it is not a record this binary can open",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "foreign.db")
			foreign, err := sql.Open("sqlite", source)
			if err != nil {
				t.Fatal(err)
			}
			defer foreign.Close()
			foreign.SetMaxOpenConns(1)
			for _, statement := range append([]string{"PRAGMA journal_mode = WAL"}, test.statements...) {
				if _, err := foreign.Exec(statement); err != nil {
					t.Fatalf("%s: %v", statement, err)
				}
			}

			path := filepath.Join(t.TempDir(), "varve.db")
			suffixes := []string{"", "-wal", "-shm"}
			before := make(map[string][]byte)
			for _, suffix := range suffixes {
				content, err := os.ReadFile(source + suffix)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path+suffix, content, 0o600); err != nil {
					t.Fatal(err)
				}
				before[suffix] = content
			}
			if len(before["-wal"]) == 0 || len(before["-shm"]) == 0 {
				t.Fatalf("foreign -wal is %d bytes and -shm %d bytes, want both nonempty", len(before["-wal"]), len(before["-shm"]))
			}
			if stamp := before[""][68:72]; !bytes.Equal(stamp, make([]byte, 4)) {
				t.Fatalf("foreign database header carries application ID bytes %x, want none", stamp)
			}

			store, err := Open(t.Context(), path)
			if err == nil {
				_ = store.Close()
				t.Fatal("Open succeeded on a foreign database")
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("Open error = %v, want it to contain %q", err, test.want)
			}

			for _, suffix := range suffixes {
				after, err := os.ReadFile(path + suffix)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(after, before[suffix]) {
					t.Errorf("varve.db%s changed during the refusal", suffix)
				}
			}
		})
	}
}

// TestOpenRefusesNegativeApplicationIDAsSigned checks that the refusal of a
// database stamped with a negative application ID names the ID as SQLite
// reports it.
func TestOpenRefusesNegativeApplicationIDAsSigned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	runForeignStatements(t, path,
		"CREATE TABLE goose_db_version (revision TEXT)",
		"PRAGMA application_id = -1",
	)

	store, err := Open(t.Context(), path)
	if err == nil {
		_ = store.Close()
		t.Fatal("Open succeeded on a foreign database")
	}
	want := "database " + path + " carries application ID -1, not varve's, so it is not a record this binary can open. Set VARVE_HOME to another record folder"
	if err.Error() != want {
		t.Errorf("Open error = %q, want %q", err, want)
	}
}

// TestValidateSchemaVersionRefusesForeignIDBeforeGoose checks that a
// database stamped with another application's ID is refused for its ID even
// when its goose_db_version table has another application's columns.
func TestValidateSchemaVersionRefusesForeignIDBeforeGoose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	runForeignStatements(t, path,
		"CREATE TABLE goose_db_version (revision TEXT)",
		"INSERT INTO goose_db_version VALUES ('a1')",
		"PRAGMA application_id = 42",
	)

	db, err := openDatabase(t.Context(), readDataSourceName(path), "test database")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = validateSchemaVersion(t.Context(), db, path)
	want := "database " + path + " carries application ID 42, not varve's, so it is not a record this binary can open. Set VARVE_HOME to another record folder"
	if err == nil || err.Error() != want {
		t.Errorf("validateSchemaVersion error = %v, want %q", err, want)
	}
}

// runForeignStatements runs statements on the database at path through a
// connection of its own, in SQLite's default rollback-journal mode.
func runForeignStatements(t *testing.T, path string, statements ...string) {
	t.Helper()

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}
