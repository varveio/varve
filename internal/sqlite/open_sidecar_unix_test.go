// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSidecarRepairRefusesAReplacedSidecar replaces a record's -wal file,
// after the open has checked the entries beside the record, by a symbolic
// link to or a second name of a read-only file elsewhere. The repair is
// refused, and the other file and the link keep their mode.
func TestSidecarRepairRefusesAReplacedSidecar(t *testing.T) {
	for _, replacement := range []struct {
		name string
		link func(string, string) error
	}{
		{name: "symbolic link", link: os.Symlink},
		{name: "hard link", link: os.Link},
	} {
		t.Run(replacement.name, func(t *testing.T) {
			skipAsRoot(t)
			path := freshRecord(t)
			other := filepath.Join(t.TempDir(), "other")
			if err := os.WriteFile(other, []byte("other"), 0o400); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path + "-wal"); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if err := replacement.link(other, path+"-wal"); err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(path + "-wal")
			if err != nil {
				t.Fatal(err)
			}

			err = setSidecarPermissions(path)
			if err == nil || !strings.Contains(err.Error(), path+"-wal") {
				t.Errorf("repair of a %s = %v, want a refusal naming the -wal file", replacement.name, err)
			}
			info, err := os.Stat(other)
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != 0o400 {
				t.Errorf("linked file after the repair has mode %o, want 400", mode)
			}
			after, err := os.Lstat(path + "-wal")
			if err != nil {
				t.Fatal(err)
			}
			if after.Mode() != before.Mode() {
				t.Errorf("-wal after the repair is %v, want %v", after.Mode(), before.Mode())
			}
		})
	}
}

// TestOpenRefusesADirectorySidecar puts a directory where the record's -wal
// file goes. The open is refused and the directory keeps its mode.
func TestOpenRefusesADirectorySidecar(t *testing.T) {
	skipAsRoot(t)
	path := freshRecord(t)
	if err := os.Remove(path + "-wal"); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+"-wal", 0o700); err != nil {
		t.Fatal(err)
	}

	store, err := Open(context.Background(), path)
	if err == nil {
		_ = store.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("Open with a directory -wal = %v, want a refusal of a file that is not regular", err)
	}
	info, err := os.Lstat(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Errorf("-wal after the open is %v, want a directory of mode 700", info.Mode())
	}
}
