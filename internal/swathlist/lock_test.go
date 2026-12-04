// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestLockCreateProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inventory.owner")

	lock, err := CreateLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateLock(path); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second CreateLock error = %v, want fs.ErrExist", err)
	}
	if held, err := ProbeLock(path); err != nil || !held {
		t.Fatalf("ProbeLock = (%v, %v), want held", held, err)
	}

	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if held, err := ProbeLock(path); err != nil || held {
		t.Fatalf("ProbeLock after Close = (%v, %v), want free", held, err)
	}
}

func TestLockMissingFileIsNotFree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.owner")

	if _, err := ProbeLock(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ProbeLock error = %v, want fs.ErrNotExist", err)
	}
}

func TestSharedLockAllowsAnotherReaderAndExcludesWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inventory.owner")
	lock, err := CreateLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}

	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := lockNonblocking(reader, false); err != nil {
		t.Fatal(err)
	}
	if held, err := ProbeLock(path); err != nil || held {
		t.Fatalf("ProbeLock with a shared reader = (%v, %v), want compatible", held, err)
	}

	writer, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := lockNonblocking(writer, true); !errors.Is(err, ErrLockHeld) {
		t.Fatalf("exclusive lock with a shared reader = %v, want ErrLockHeld", err)
	}
}
