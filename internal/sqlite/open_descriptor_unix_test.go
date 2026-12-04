// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/varveio/varve/internal/testtemp"
)

// TestOpenWithAFIFOMigrationLock puts a named pipe with no writer where the
// record's migration lock goes. The open is refused, naming the lock,
// without waiting on the pipe, and the pipe is left as it was.
func TestOpenWithAFIFOMigrationLock(t *testing.T) {
	path := freshRecord(t)
	lockPath := path + ".migrate.lock"
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(lockPath, 0o600); err != nil {
		t.Fatal(err)
	}

	err := returnsWithin(t, lockPath, func() error {
		store, err := Open(context.Background(), path)
		if err == nil {
			err = store.Close()
		}
		return err
	})
	want := lockPath + " is not a regular file"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Open with a FIFO migration lock = %v, want it to contain %q", err, want)
	}
	if info, err := os.Lstat(lockPath); err != nil || info.Mode().Type() != os.ModeNamedPipe {
		t.Errorf("migration lock after the refusal = (%v, %v), want the named pipe", info, err)
	}
}

// TestOpenKeepsLocksOfOpenRecord holds a read transaction on a record, at
// the owner-only mode and at another mode the owner can read and write, and
// checks, from another process, that a writable Open of the record leaves
// the transaction's SHARED lock on the database file in place. The record
// keeps its mode while the read store is open, and an Open after it is
// closed gives it the owner-only mode.
func TestOpenKeepsLocksOfOpenRecord(t *testing.T) {
	for _, mode := range []os.FileMode{0o600, 0o644} {
		t.Run(fmt.Sprintf("mode %o", mode), func(t *testing.T) {
			path := freshRecord(t)
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}

			reader, _, err := OpenRead(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			tx, err := reader.db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			var count int
			if err := tx.QueryRow("SELECT count(*) FROM machines").Scan(&count); err != nil {
				t.Fatal(err)
			}
			if got := runLockProbe(t, path); got != "held" {
				t.Fatalf("lock probe before the writable open = %q, want held", got)
			}

			writer, err := Open(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			if got := runLockProbe(t, path); got != "held" {
				t.Errorf("lock probe after the writable open = %q, want held: the read transaction lost its SHARED lock", got)
			}
			assertMode(t, path, mode)

			if err := errors.Join(tx.Rollback(), reader.Close(), writer.Close()); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			if err := reopened.Close(); err != nil {
				t.Fatal(err)
			}
			assertMode(t, path, 0o600)
		})
	}
}

// TestOpenHoldsConnectionsWhileItCreatesTheRecord stops a first Open
// between its creation of the record and the close of that descriptor. A
// store from OpenRead in this process could find the new file there and
// take SQLite's locks on it, which the close would release, so no
// connection of this process may be counted (openRecords) until the close
// has returned.
func TestOpenHoldsConnectionsWhileItCreatesTheRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	reached := false
	countable := false
	recordCreated = func(created string) {
		if created != path {
			return
		}
		reached = true
		if openRecords.mu.TryLock() {
			countable = true
			openRecords.mu.Unlock()
		}
	}
	defer func() { recordCreated = nil }()

	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if !reached {
		t.Fatal("the open never reached the point between the record's creation and its close")
	}
	if countable {
		t.Error("a connection of the record could open between its creation and the close, which releases that connection's locks")
	}
}

// TestOpenRefusesADatabaseCreatedBeforeTheRecord has another application
// create its database at the record's path after the open has found no
// record there and just before the open creates one. The open must
// validate that database as it finds it and refuse it unchanged: no -wal
// file, its journal mode, its tables and its mode as they were.
func TestOpenRefusesADatabaseCreatedBeforeTheRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	reached := false
	recordCreating = func(creating string) {
		if creating != path || reached {
			return
		}
		reached = true
		runForeignStatements(t, path,
			"CREATE TABLE invoices (id INTEGER PRIMARY KEY, total INTEGER)",
			"PRAGMA application_id = 42",
		)
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { recordCreating = nil }()

	store, err := Open(t.Context(), path)
	if err == nil {
		_ = store.Close()
	}
	if !reached {
		t.Fatal("the open never reached the point before the record's creation")
	}
	if err == nil || !strings.Contains(err.Error(), "is not a record this binary can open") {
		t.Fatalf("Open error = %v, want the not-a-record refusal", err)
	}

	assertForeignUnchanged(t, path, 0o644)
}

// TestOpenRefusesADatabaseMovedInAfterValidation has another process move
// its database to the record's path after the open has validated the
// record it created and closed that connection. The open must refuse it
// unchanged: of mode 644, before the mode repair changes it; of mode 600,
// which the repair leaves, before the writable connection sets WAL mode or
// migrates it.
func TestOpenRefusesADatabaseMovedInAfterValidation(t *testing.T) {
	for _, mode := range []os.FileMode{0o644, 0o600} {
		t.Run(mode.String(), func(t *testing.T) {
			folder := t.TempDir()
			path := filepath.Join(folder, "varve.db")
			foreign := filepath.Join(folder, "invoices.db")
			runForeignStatements(t, foreign,
				"CREATE TABLE invoices (id INTEGER PRIMARY KEY, total INTEGER)",
				"PRAGMA application_id = 42",
			)
			if err := os.Chmod(foreign, mode); err != nil {
				t.Fatal(err)
			}

			reached := false
			recordValidated = func(validated string) {
				if validated != path || reached {
					return
				}
				reached = true
				if err := os.Rename(foreign, path); err != nil {
					t.Fatal(err)
				}
			}
			defer func() { recordValidated = nil }()

			store, err := Open(t.Context(), path)
			if err == nil {
				_ = store.Close()
			}
			if !reached {
				t.Fatal("the open never reached the point between the validation and the mode repair")
			}
			if err == nil || !strings.Contains(err.Error(), "was moved or replaced while varve opened it") {
				t.Fatalf("Open error = %v, want the replaced-record refusal", err)
			}

			assertForeignUnchanged(t, path, mode)
		})
	}
}

// assertForeignUnchanged checks that the other application's database at
// path, of one invoices table in rollback-journal mode, kept fileMode, has no
// -wal file and holds only its own table.
func assertForeignUnchanged(t *testing.T, path string, fileMode os.FileMode) {
	t.Helper()

	if _, err := os.Lstat(path + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("-wal file after the refusal: %v, want none", err)
	}
	assertMode(t, path, fileMode)

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mode string
	// Inline: sqlc cannot express a PRAGMA.
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "delete" {
		t.Errorf("journal_mode after the refusal = %q, want delete", mode)
	}
	var tables int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type = 'table'").Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 1 {
		t.Errorf("tables after the refusal = %d, want only the other application's one", tables)
	}
}

// TestOpenRefusesASocketShm puts a Unix-domain
// socket where the -shm file of a record of mode 644 goes. Open and
// OpenRead each refuse it, naming the -shm file, before SQLite is handed
// it and before any mode changes: the record keeps its mode and contents.
func TestOpenRefusesASocketShm(t *testing.T) {
	opens := map[string]func(path string) error{
		"Open": func(path string) error {
			store, err := Open(t.Context(), path)
			if err == nil {
				err = errors.Join(store.Close(), errors.New("opened"))
			}
			return err
		},
		"OpenRead": func(path string) error {
			store, _, err := OpenRead(t.Context(), path)
			if err == nil {
				err = errors.Join(store.Close(), errors.New("opened"))
			}
			return err
		},
	}
	for name, open := range opens {
		t.Run(name, func(t *testing.T) {
			path := freshSocketRecord(t)
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path + "-shm"); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			listener, err := net.Listen("unix", path+"-shm")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			before := snapshotFiles(t, []string{path, path + "-wal", path + "-journal"})

			err = open(path)
			want := path + "-shm is not a regular file"
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s with a socket -shm = %v, want it to contain %q", name, err, want)
			}
			assertMode(t, path, 0o644)
			requireFilesUnchanged(t, name, before)
		})
	}
}

// TestOpenRefusesAForeignDatabaseWithItsMode leaves a database of mode 644
// that another application stamped where the record goes. Open refuses it
// and leaves its mode as it was.
func TestOpenRefusesAForeignDatabaseWithItsMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	runForeignStatements(t, path, "PRAGMA journal_mode = DELETE", "PRAGMA application_id = 42", "CREATE TABLE t (id INTEGER)")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := Open(t.Context(), path)
	if err == nil {
		_ = store.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "carries application ID 42") {
		t.Fatalf("Open of a foreign database = %v, want a refusal of its application ID", err)
	}
	assertMode(t, path, 0o644)
}

// TestRecordFileOpensRefuseALinkOrAPipe gives each open of a record file
// by its descriptor a symbolic link or a named pipe with no writer, as an
// entry put in place after the check by name would be. Each refuses it,
// naming the file, without following the link or waiting on the pipe, and
// the link's target keeps its contents and mode.
func TestRecordFileOpensRefuseALinkOrAPipe(t *testing.T) {
	opens := map[string]func(path string) error{
		"header read": func(path string) error {
			_, _, _, err := committedApplicationID(path)
			return err
		},
		"log read": func(path string) error {
			_, _, err := walApplicationID(path)
			return err
		},
		"mode change": func(path string) error {
			folder, err := openRecordFolder(filepath.Dir(path))
			if err != nil {
				return err
			}
			defer func() { _ = unix.Close(folder) }()

			return setEntryMode(folder, path, nil)
		},
	}
	for name, open := range opens {
		t.Run(name+" of a link", func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "foreign.db")
			runForeignStatements(t, target, "PRAGMA journal_mode = DELETE", "PRAGMA application_id = 42", "CREATE TABLE t (id INTEGER)")
			if err := os.Chmod(target, 0o644); err != nil {
				t.Fatal(err)
			}
			before := snapshotFiles(t, []string{target})
			path := filepath.Join(t.TempDir(), "varve.db")
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}

			err := open(path)
			want := path + " is a symbolic link"
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s through a link = %v, want it to contain %q", name, err, want)
			}
			requireFilesUnchanged(t, name, before)
			if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o644 {
				t.Errorf("link target after the %s = (%v, %v), want mode 644", name, info, err)
			}
		})

		t.Run(name+" of a pipe", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "varve.db")
			if err := unix.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}

			err := returnsWithin(t, path, func() error { return open(path) })
			want := path + " is not a regular file"
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s of a pipe = %v, want it to contain %q", name, err, want)
			}
		})
	}
}

// returnsWithin runs run and returns its error, and fails the test if it
// does not return within a deadline. On the deadline it opens the named
// pipe at pipe for writing without blocking, which releases an open
// blocked on it, waits a bounded time for run to return, so that it does
// not outlive the test's temporary folder, and fails.
func returnsWithin(t *testing.T, pipe string, run func() error) error {
	t.Helper()

	done := make(chan error, 1)
	go func() { done <- run() }()

	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	select {
	case err := <-done:
		return err
	case <-deadline.C:
		if writer, err := unix.Open(pipe, unix.O_WRONLY|unix.O_NONBLOCK, 0); err == nil {
			_ = unix.Close(writer)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
		t.Fatalf("the open did not return: it waited on the named pipe %s", pipe)
		return nil
	}
}

// freshSocketRecord is freshRecord in a directory short enough that a Unix
// socket can be bound at the record's -shm or -wal path.
func freshSocketRecord(t *testing.T) string {
	t.Helper()

	path := filepath.Join(testtemp.SocketDirectory(t), "varve.db")
	if err := closeOpened(Open(context.Background(), path)); err != nil {
		t.Fatal(err)
	}
	return path
}
