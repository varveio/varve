// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestOpenWritesAfterAReadOfAReadOnlyRecord reads a record whose file the
// user made read-only, so SQLite creates its -wal and -shm files with that
// mode, then restores the file's mode: the next writable open writes.
func TestOpenWritesAfterAReadOfAReadOnlyRecord(t *testing.T) {
	skipAsRoot(t)
	ctx := context.Background()
	path := freshRecord(t)

	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	reader, exists, err := OpenRead(ctx, path)
	if err != nil || !exists {
		t.Fatalf("OpenRead = (%v, %v), want the record", exists, err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open after restoring the mode: %v", err)
	}
	defer store.Close()
	if _, err := store.db.ExecContext(ctx, "CREATE TABLE writable_probe (id INTEGER)"); err != nil {
		t.Fatalf("write after restoring the mode: %v", err)
	}
}

// TestReadOfAReadOnlyRecordKeepsCommittedFrames leaves a record as a process
// that died holding it does, with a committed row only in its -wal file,
// and makes the record and its -wal file read-only. A read sees the row and
// leaves the frames in place, and once the record's mode is restored a
// writable open recovers the row and writes.
func TestReadOfAReadOnlyRecordKeepsCommittedFrames(t *testing.T) {
	skipAsRoot(t)
	ctx := context.Background()
	source := freshRecord(t)
	writer := rawDatabase(t, source)
	defer writer.Close()
	execAll(t, writer,
		"PRAGMA wal_autocheckpoint = 0",
		"INSERT INTO machines (machine_id, name, description, created_at, updated_at) VALUES (zeroblob(12), 'noted', 'committed', '', '')",
	)

	path := filepath.Join(t.TempDir(), "home", "varve.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	copyLiveWAL(t, source, path)
	frames := readFixtureFile(t, path+"-wal")
	restore := makeRecordReadOnly(t, path)
	restoreWAL := makeRecordReadOnly(t, path+"-wal")

	reader, exists, err := OpenRead(ctx, path)
	if err != nil || !exists {
		t.Fatalf("OpenRead = (%v, %v), want the record", exists, err)
	}
	assertNote(t, reader)
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if got := readFixtureFile(t, path+"-wal"); string(got) != string(frames) {
		t.Fatalf("-wal after the read holds %d bytes, want the %d committed", len(got), len(frames))
	}

	restore()
	restoreWALBeforeWrite(restoreWAL)
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open after restoring the mode: %v", err)
	}
	defer store.Close()
	assertNote(t, store)
	if _, err := store.db.ExecContext(ctx, "UPDATE machines SET description = 'written'"); err != nil {
		t.Fatalf("write after restoring the mode: %v", err)
	}
}

// TestWritableOpenKeepsAReadOnlyRecordReadOnly makes a record read-only and
// reads it, so SQLite leaves read-only -wal and -shm files beside it, then
// opens it to write twice without restoring its mode. The record and its
// sidecars keep their mode, and each write fails as one to a read-only
// file does.
func TestWritableOpenKeepsAReadOnlyRecordReadOnly(t *testing.T) {
	skipAsRoot(t)
	ctx := context.Background()
	path := freshRecord(t)

	makeRecordReadOnly(t, path)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	reader, exists, err := OpenRead(ctx, path)
	if err != nil || !exists {
		t.Fatalf("OpenRead = (%v, %v), want the record", exists, err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		store, err := Open(ctx, path)
		if err != nil {
			t.Fatalf("Open %d of a read-only record: %v", attempt, err)
		}
		_, err = store.db.ExecContext(ctx, "CREATE TABLE writable_probe (id INTEGER)")
		err = classify(err)
		if closeErr := store.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err == nil || !strings.Contains(err.Error(), "its file is read-only") {
			t.Fatalf("write after Open %d = %v, want the read-only file error", attempt, err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != before.Mode() || info.Mode().Perm()&0o222 != 0 {
			t.Fatalf("record after Open %d has mode %v, want %v", attempt, info.Mode(), before.Mode())
		}
		checkReadOnlyModes(t, path)
	}
}

func assertNote(t *testing.T, store *Store) {
	t.Helper()

	var body string
	if err := store.db.QueryRowContext(context.Background(), "SELECT description FROM machines").Scan(&body); err != nil || body != "committed" {
		t.Fatalf("note = (%q, %v), want the committed row", body, err)
	}
}

func skipAsRoot(t *testing.T) {
	t.Helper()

	if testtemp.IsRoot() {
		t.Skip("root ignores file modes")
	}
}

// makeRecordReadOnly removes write permission and restores the original mode
// on cleanup, or sooner when the test starts a writable open.
func makeRecordReadOnly(t *testing.T, path string) func() {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	restore := sync.OnceFunc(func() {
		if err := os.Chmod(path, info.Mode()); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
	})
	t.Cleanup(restore)
	return restore
}
