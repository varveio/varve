// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpenRefusesUnstampedWALDatabaseWithoutTouchingSidecars places a
// foreign WAL database that carries no application ID, at an applied goose
// version, where the record belongs, with each arrangement of its -wal,
// -shm and -journal files that a read-only check can read without writing
// them, and checks that every entry point refuses it and leaves each of
// those files present or absent and byte-identical.
func TestOpenRefusesUnstampedWALDatabaseWithoutTouchingSidecars(t *testing.T) {
	live, checkpointed := unstampedWALFixture(t)
	// A rollback journal whose header is zeroed is cold: SQLite reads past it.
	coldJournal := make([]byte, 512)

	arrangements := []struct {
		name  string
		files map[string][]byte
	}{
		{name: "frames and -shm", files: live},
		{name: "frames, -shm and a cold -journal", files: map[string][]byte{"": live[""], "-wal": live["-wal"], "-shm": live["-shm"], "-journal": coldJournal}},
		{name: "empty -wal and -shm", files: map[string][]byte{"": checkpointed[""], "-wal": {}, "-shm": checkpointed["-shm"]}},
		{name: "empty -wal and no -shm", files: map[string][]byte{"": checkpointed[""], "-wal": {}}},
		{name: "no -wal and -shm", files: map[string][]byte{"": checkpointed[""], "-shm": checkpointed["-shm"]}},
		{name: "no -wal and no -shm", files: map[string][]byte{"": checkpointed[""]}},
	}
	opens := append(recordOpens, recordOpen{name: "OpenExisting", open: OpenExisting})

	for _, arrangement := range arrangements {
		for _, opening := range opens {
			t.Run(arrangement.name+"/"+opening.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "varve.db")
				for suffix, content := range arrangement.files {
					if err := os.WriteFile(path+suffix, content, 0o600); err != nil {
						t.Fatal(err)
					}
				}

				store, err := opening.open(context.Background(), path)
				if err == nil {
					_ = store.Close()
					t.Fatal("open succeeded on a foreign database")
				}
				want := "carries application ID 0, not varve's"
				if !strings.Contains(err.Error(), want) {
					t.Errorf("open error = %v, want it to contain %q", err, want)
				}

				for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
					before, existed := arrangement.files[suffix]
					after, err := os.ReadFile(path + suffix)
					switch {
					case errors.Is(err, fs.ErrNotExist) && existed:
						t.Errorf("the refusal removed varve.db%s", suffix)
					case errors.Is(err, fs.ErrNotExist):
					case err != nil:
						t.Fatal(err)
					case !existed:
						t.Errorf("the refusal created varve.db%s", suffix)
					case !bytes.Equal(after, before):
						t.Errorf("the refusal changed varve.db%s", suffix)
					}
				}
			})
		}
	}
}

// unstampedWALFixture builds a foreign WAL database with no application ID
// that holds goose's version table at applied version 1, and returns its
// files by suffix twice: while its -wal file holds the frames, and after a
// checkpoint has moved them into the database and emptied the -wal file.
func unstampedWALFixture(t *testing.T) (live, checkpointed map[string][]byte) {
	t.Helper()

	source := filepath.Join(t.TempDir(), "foreign.db")
	foreign, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatal(err)
	}
	defer foreign.Close()
	foreign.SetMaxOpenConns(1)

	statements := []string{
		"PRAGMA journal_mode = WAL",
		"CREATE TABLE invoices (id INTEGER PRIMARY KEY, total INTEGER)",
		"CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))",
		"INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1), (1, 1)",
	}
	for _, statement := range statements {
		if _, err := foreign.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	live = readFixtureFiles(t, source, "", "-wal", "-shm")
	if len(live["-wal"]) == 0 {
		t.Fatal("the foreign -wal file holds no frames")
	}

	if _, err := foreign.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	checkpointed = readFixtureFiles(t, source, "", "-shm")
	if stamp := checkpointed[""][applicationIDOffset : applicationIDOffset+4]; !bytes.Equal(stamp, make([]byte, 4)) {
		t.Fatalf("foreign database header carries application ID bytes %x, want none", stamp)
	}

	return live, checkpointed
}

func readFixtureFiles(t *testing.T, path string, suffixes ...string) map[string][]byte {
	t.Helper()

	files := make(map[string][]byte)
	for _, suffix := range suffixes {
		files[suffix] = readFixtureFile(t, path+suffix)
	}
	return files
}
