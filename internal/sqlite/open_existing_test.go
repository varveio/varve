// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// TestOpenExistingKeepsTheJournalModeOfADatabaseItRefuses opens, as a
// settlement does, a SQLite database in rollback-journal mode that holds
// no record: the open is refused, and the database keeps its journal mode.
func TestOpenExistingKeepsTheJournalModeOfADatabaseItRefuses(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "varve.db")
	other, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// PRAGMA and a schema that is not the record's: sqlc writes neither.
	for _, statement := range []string{"PRAGMA journal_mode=DELETE", "CREATE TABLE notes (body TEXT)"} {
		if _, err := other.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}

	if store, err := OpenExisting(ctx, path); err == nil {
		_ = store.Close()
		t.Fatal("OpenExisting opened a database that holds no record")
	}

	if mode := journalMode(t, path); mode != "delete" {
		t.Fatalf("journal_mode = %q, want delete", mode)
	}
}

func TestCheckDataSourceNameForStampedWALWithJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	leaveCurrentWAL(t, path)
	if err := os.WriteFile(path+"-journal", make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	sidecars, err := inspectSidecars(path)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := checkDataSourceName(path, sidecars), readDataSourceName(path); got != want {
		t.Fatalf("checkDataSourceName = %q, want plain read-only DSN %q", got, want)
	}
}

// journalMode reads the journal mode of the database at path.
func journalMode(t *testing.T, path string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var mode string
	// PRAGMA: sqlc writes no pragma query.
	if err := db.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	return mode
}
