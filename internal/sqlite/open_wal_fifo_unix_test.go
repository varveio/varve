// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestOpenReadWithAFIFOLog puts a named pipe with no writer where the
// record's -wal file goes. A record in rollback-journal mode and one in
// WAL mode are each refused before SQLite is handed the pipe, the second
// with every file as it was. Neither open may wait on the pipe.
func TestOpenReadWithAFIFOLog(t *testing.T) {
	t.Run("rollback journal", func(t *testing.T) {
		path := freshRecord(t)
		runForeignStatements(t, path, "PRAGMA journal_mode = DELETE")
		makeLogFIFO(t, path)

		store, _, err := openReadWithin(t, path, path+"-wal")
		if err == nil {
			_ = store.Close()
		}
		want := path + "-wal is not a regular file"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("OpenRead of a rollback-journal record with a FIFO -wal = %v, want it to contain %q", err, want)
		}
	})

	t.Run("WAL", func(t *testing.T) {
		path := freshRecord(t)
		makeLogFIFO(t, path)
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if before[readVersionOffset] != walReadVersion {
			t.Fatalf("record header read version = %d, want WAL", before[readVersionOffset])
		}
		_, shmErr := os.Lstat(path + "-shm")

		store, _, err := openReadWithin(t, path, path+"-wal")
		if err == nil {
			_ = store.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "-wal is not a regular file") {
			t.Fatalf("OpenRead with a FIFO -wal = %v, want a refusal of a file that is not regular", err)
		}

		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, before) {
			t.Error("varve.db changed during the refusal")
		}
		if info, err := os.Lstat(path + "-wal"); err != nil || info.Mode().Type() != os.ModeNamedPipe {
			t.Errorf("-wal after the refusal = (%v, %v), want the named pipe", info, err)
		}
		if _, err := os.Lstat(path + "-shm"); (err == nil) != (shmErr == nil) {
			t.Errorf("-shm after the refusal: %v, before: %v", err, shmErr)
		}
	})
}

// TestOpenReadWithAFIFORecord puts a named pipe with no writer where the
// record goes. The open is refused, naming the record, without waiting on
// the pipe, and the pipe is left as it was.
func TestOpenReadWithAFIFORecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	store, _, err := openReadWithin(t, path, path)
	if err == nil {
		_ = store.Close()
	}
	want := path + " is not a regular file"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("OpenRead with a FIFO record = %v, want it to contain %q", err, want)
	}

	if info, err := os.Lstat(path); err != nil || info.Mode().Type() != os.ModeNamedPipe {
		t.Errorf("varve.db after the refusal = (%v, %v), want the named pipe", info, err)
	}
}

// TestOpenReadWithASocketLog puts a Unix-domain socket, which an open of a
// file cannot open, where the record's -wal file goes. The open is refused,
// naming the log, with every file as it was.
func TestOpenReadWithASocketLog(t *testing.T) {
	path := freshSocketRecord(t)
	if err := os.Remove(path + "-wal"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path+"-wal")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	before := snapshotFiles(t, []string{path, path + "-shm", path + "-journal"})

	store, _, err := OpenRead(t.Context(), path)
	if err == nil {
		_ = store.Close()
	}
	want := path + "-wal is not a regular file"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("OpenRead with a socket -wal = %v, want it to contain %q", err, want)
	}

	requireFilesUnchanged(t, "OpenRead", before)
	if info, err := os.Lstat(path + "-wal"); err != nil || info.Mode().Type() != os.ModeSocket {
		t.Errorf("-wal after the refusal = (%v, %v), want the socket", info, err)
	}
}

// TestOpenRefusesALogBesideARollbackHeaderUnchanged leaves a foreign
// database whose header is in rollback-journal mode beside a -wal file that
// commits application ID 42, with and without its -shm file. SQLite reads
// that log on open, so OpenRead and Open must each refuse the database
// before opening it, with every file as it was and no -shm file created.
func TestOpenRefusesALogBesideARollbackHeaderUnchanged(t *testing.T) {
	opens := map[string]func(string) error{
		"OpenRead": func(path string) error {
			store, _, err := OpenRead(t.Context(), path)
			if err == nil {
				err = errors.Join(errors.New("OpenRead succeeded"), store.Close())
			}
			return err
		},
		"Open": func(path string) error {
			store, err := Open(t.Context(), path)
			if err == nil {
				err = errors.Join(errors.New("Open succeeded"), store.Close())
			}
			return err
		},
	}
	for _, shm := range []bool{false, true} {
		for name, open := range opens {
			t.Run(fmt.Sprintf("%s with -shm %t", name, shm), func(t *testing.T) {
				path := leaveLogBesideRollbackHeader(t, shm)
				before := snapshotFiles(t, []string{path, path + "-wal", path + "-shm", path + "-journal"})

				err := open(path)
				want := "-wal holds a write-ahead log beside a database in rollback-journal mode"
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s error = %v, want it to contain %q", name, err, want)
				}
				requireFilesUnchanged(t, name, before)
			})
		}
	}
}

// leaveLogBesideRollbackHeader copies a foreign WAL database whose -wal
// file alone commits application ID 42, with its -shm file when shm is
// true, and sets the copied header's file format versions to
// rollback-journal mode.
func leaveLogBesideRollbackHeader(t *testing.T, shm bool) string {
	t.Helper()

	source := filepath.Join(t.TempDir(), "foreign.db")
	db := rawDatabase(t, source)
	defer db.Close()
	execAll(t, db,
		"PRAGMA wal_autocheckpoint = 0",
		"CREATE TABLE invoices (id INTEGER PRIMARY KEY, total INTEGER)",
		"PRAGMA wal_checkpoint(TRUNCATE)",
		"PRAGMA application_id = 42",
	)

	path := filepath.Join(t.TempDir(), "varve.db")
	copyLiveWAL(t, source, path)
	if !shm {
		if err := os.Remove(path + "-shm"); err != nil {
			t.Fatal(err)
		}
	}

	header, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if id := binary.BigEndian.Uint32(header[applicationIDOffset:]); id != 0 {
		t.Fatalf("header application ID = %d, want 42 only in the -wal file", id)
	}
	header[readVersionOffset-1] = 1
	header[readVersionOffset] = 1
	if err := os.WriteFile(path, header, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// makeLogFIFO replaces the -wal file of the closed record at path with a
// named pipe.
func makeLogFIFO(t *testing.T, path string) {
	t.Helper()

	if err := os.Remove(path + "-wal"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path+"-wal", 0o600); err != nil {
		t.Fatal(err)
	}
}

// openReadWithin runs OpenRead on path and fails the test if it does not
// return within a deadline (returnsWithin), releasing an open blocked on
// the named pipe at pipe.
func openReadWithin(t *testing.T, path, pipe string) (*Store, bool, error) {
	t.Helper()

	var store *Store
	var exists bool
	err := returnsWithin(t, pipe, func() error {
		var err error
		store, exists, err = OpenRead(t.Context(), path)
		return err
	})
	return store, exists, err
}
