// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestOpenRefusesAnEntryReplacedAfterTheFolderCheck starts from a record
// folder its group can write and, once the open has checked the folder and
// the entries in it, replaces the migration lock by a symbolic link to a
// file not yet there. The folder is already the owner's alone when the
// entries have been checked, and the open is refused without opening the
// link, so the file it names is never created.
func TestOpenRefusesAnEntryReplacedAfterTheFolderCheck(t *testing.T) {
	skipAsRoot(t)
	path := freshRecord(t)
	folder := filepath.Dir(path)
	if err := os.Chmod(folder, 0o770); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")

	var checkedMode os.FileMode
	replaced := false
	recordFolderPrepared = func(prepared string) {
		if prepared != path || replaced {
			return
		}
		info, err := os.Stat(folder)
		if err != nil {
			t.Error(err)
			return
		}
		checkedMode = info.Mode().Perm()
		if err := os.Remove(path + ".migrate.lock"); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
		if err := os.Symlink(target, path+".migrate.lock"); err != nil {
			t.Error(err)
		}
		replaced = true
	}
	defer func() { recordFolderPrepared = nil }()

	store, err := Open(context.Background(), path)
	if err == nil {
		_ = store.Close()
	}
	if !replaced {
		t.Fatal("the open never reached the point after its folder check")
	}
	if checkedMode != 0o700 {
		t.Errorf("record folder has mode %o once its entries are checked, want 700", checkedMode)
	}
	if _, statErr := os.Lstat(target); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("the link's target after the open: %v, want it never created", statErr)
	}
	if err == nil || !strings.Contains(err.Error(), path+".migrate.lock is a symbolic link") {
		t.Errorf("Open with a replaced migration lock = %v, want a refusal of the symbolic link", err)
	}
}

// TestOpenRefusesTheSidecarRepairWhileARecordReaderIsOpen keeps a store
// from OpenRead of a read-only record open, so its -wal and -shm files are
// read-only and SQLite holds its locks on the -shm file, then restores the
// record's mode and opens it to write in the same process. The open is
// refused and opens no sidecar: the sidecars keep their mode and the
// reader still reads. Once the reader is closed, the open repairs them and
// writes.
func TestOpenRefusesTheSidecarRepairWhileARecordReaderIsOpen(t *testing.T) {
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
	defer reader.Close()
	assertSidecarModes(t, path, 0o400)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := Open(ctx, path)
	if err == nil {
		_ = store.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "while this process has the record open") {
		t.Fatalf("Open while a reader is open = %v, want the sidecar repair refused", err)
	}
	assertSidecarModes(t, path, 0o400)
	if _, err := validateSchemaVersion(ctx, reader.db, path); err != nil {
		t.Fatalf("read through the open reader after the refused Open: %v", err)
	}

	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("Open after closing the reader: %v", err)
	}
	defer store.Close()
	if _, err := store.db.ExecContext(ctx, "CREATE TABLE writable_probe (id INTEGER)"); err != nil {
		t.Fatalf("write after closing the reader: %v", err)
	}
}

// TestOpenRefusesTheSidecarRepairWhileAConnectionOutlivesItsStore keeps a
// read transaction of a store from OpenRead of a read-only record open
// across the store's Close, so that its connection still holds SQLite's
// locks on the -shm file, then restores the record's mode and opens it to
// write in the same process. The open is refused and the held connection
// still reads. Once the transaction ends, the open repairs and writes.
func TestOpenRefusesTheSidecarRepairWhileAConnectionOutlivesItsStore(t *testing.T) {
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
	held, err := reader.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Rollback() }()
	if _, err := readCatalog(ctx, held); err != nil {
		t.Fatalf("read in the held transaction: %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := Open(ctx, path)
	if err == nil {
		_ = store.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "while this process has the record open") {
		t.Fatalf("Open while a connection outlives its store = %v, want the sidecar repair refused", err)
	}
	assertSidecarModes(t, path, 0o400)
	if _, err := readCatalog(ctx, held); err != nil {
		t.Fatalf("read in the held transaction after the refused Open: %v", err)
	}

	if err := held.Rollback(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("Open after the held connection closed: %v", err)
	}
	defer store.Close()
	if _, err := store.db.ExecContext(ctx, "CREATE TABLE writable_probe (id INTEGER)"); err != nil {
		t.Fatalf("write after the held connection closed: %v", err)
	}
}

// TestOpenRefusesTheSidecarRepairWhileAReaderOpenedThroughALinkIsOpen
// opens a reader of a read-only record through a symbolic link to an
// ancestor of its folder, then restores the record's mode and opens it to
// write by its direct path in the same process. Both paths name one
// record, so the open is refused.
func TestOpenRefusesTheSidecarRepairWhileAReaderOpenedThroughALinkIsOpen(t *testing.T) {
	skipAsRoot(t)
	ctx := context.Background()
	path := freshRecord(t)
	ancestor := filepath.Dir(filepath.Dir(path))
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(ancestor, link); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(link, filepath.Base(filepath.Dir(path)), filepath.Base(path))

	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	reader, exists, err := OpenRead(ctx, linked)
	if err != nil || !exists {
		t.Fatalf("OpenRead through the link = (%v, %v), want the record", exists, err)
	}
	defer reader.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := Open(ctx, path)
	if err == nil {
		_ = store.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "while this process has the record open") {
		t.Fatalf("Open by the direct path while a reader through a link is open = %v, want the sidecar repair refused", err)
	}
	assertSidecarModes(t, path, 0o400)
	if _, err := validateSchemaVersion(ctx, reader.db, linked); err != nil {
		t.Fatalf("read through the linked reader after the refused Open: %v", err)
	}
}

func assertSidecarModes(t *testing.T, path string, want os.FileMode) {
	t.Helper()

	for _, sidecar := range []string{path + "-wal", path + "-shm"} {
		info, err := os.Lstat(sidecar)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != want {
			t.Fatalf("%s has mode %o, want %o", filepath.Base(sidecar), mode, want)
		}
	}
}

// setSidecarPermissions runs the sidecar repair on the record at path as
// an open does once it has checked the entries beside the record.
func setSidecarPermissions(path string) error {
	folder, err := openRecordFolder(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(folder) }()

	return repairRecordModes(folder, path, sidecarSuffixes, nil)
}
