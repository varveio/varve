// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// sqliteSharedFirst and sqliteSharedSize are the byte range of the database
// file that SQLite's unix VFS read-locks for a connection's SHARED lock.
const (
	sqliteSharedFirst = 0x40000000 + 2
	sqliteSharedSize  = 510
)

// TestOpenReadKeepsLocksOfOpenRecord holds a read transaction on a record
// and checks, from another process, that a second OpenRead of the record
// leaves the transaction's SHARED lock on the database file in place.
func TestOpenReadKeepsLocksOfOpenRecord(t *testing.T) {
	if path := os.Getenv("VARVE_LOCK_PROBE_PATH"); path != "" {
		probeSharedLock(path)
		return
	}

	path := filepath.Join(t.TempDir(), "varve.db")
	created, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := created.Close(); err != nil {
		t.Fatal(err)
	}

	first, _, err := OpenRead(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	tx, err := first.db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var count int
	if err := tx.QueryRow("SELECT count(*) FROM machines").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if got := runLockProbe(t, path); got != "held" {
		t.Fatalf("lock probe before the second open = %q, want held", got)
	}

	second, _, err := OpenRead(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	if got := runLockProbe(t, path); got != "held" {
		t.Errorf("lock probe after the second open = %q, want held: the read transaction lost its SHARED lock", got)
	}
}

// runLockProbe runs probeSharedLock on path in a process of its own and
// returns what it printed.
func runLockProbe(t *testing.T, path string) string {
	t.Helper()

	command := exec.Command(os.Args[0], "-test.run=^TestOpenReadKeepsLocksOfOpenRecord$")
	command.Env = append(os.Environ(), "VARVE_LOCK_PROBE_PATH="+path)
	output, err := command.Output()
	if err != nil {
		t.Fatalf("lock probe: %v", err)
	}
	return strings.TrimSpace(strings.SplitN(string(output), "\n", 2)[0])
}

// probeSharedLock tries to write-lock SQLite's SHARED range of the database
// at path without waiting and prints "held" when another process holds a
// lock there, or "free" when it took the lock.
func probeSharedLock(path string) {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		os.Stdout.WriteString("error: " + err.Error() + "\n")
		return
	}
	defer file.Close()

	lock := unix.Flock_t{
		Type:   unix.F_WRLCK,
		Whence: 0,
		Start:  sqliteSharedFirst,
		Len:    sqliteSharedSize,
	}
	err = unix.FcntlFlock(file.Fd(), unix.F_SETLK, &lock)
	switch {
	case err == nil:
		os.Stdout.WriteString("free\n")
	case errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EACCES):
		os.Stdout.WriteString("held\n")
	default:
		os.Stdout.WriteString("error: " + err.Error() + "\n")
	}
}
