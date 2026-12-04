// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
)

// openFromHome is what varve does to reach its record: resolve the home,
// then open the record in it.
type openFromHome func(context.Context, Home, string) (server.Backend, func() error, error)

var homeOpens = []struct {
	name string
	open openFromHome
}{
	{name: "write", open: OpenBackend},
	{name: "read", open: OpenReadBackend},
}

// openResolvedHome resolves the home VARVE_HOME names and opens its record
// as varve does, closing it again when it opens.
func openResolvedHome(open openFromHome) error {
	home, err := ResolveHome()
	if err != nil {
		return err
	}
	_, closeRecord, err := open(context.Background(), home, "test")
	if err != nil {
		return err
	}

	return closeRecord()
}

// TestOpenRefusesALinkedDatabaseFolderHoldingARecord covers a home whose db
// entry is a symbolic link to another folder holding a valid record. The
// open is refused, and the other folder keeps its mode, its entries and its
// record's bytes: no permission change, no migration lock, no -wal or -shm.
func TestOpenRefusesALinkedDatabaseFolderHoldingARecord(t *testing.T) {
	for _, test := range homeOpens {
		t.Run(test.name, func(t *testing.T) {
			other := otherRecordFolder(t)
			home := t.TempDir()
			t.Setenv("VARVE_HOME", home)
			link := filepath.Join(home, "db")
			if err := os.Symlink(other, link); err != nil {
				t.Fatal(err)
			}
			before := snapshotFolder(t, other)

			err := openResolvedHome(test.open)
			if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "symbolic link") {
				t.Errorf("open through a linked db folder = %v, want a refusal naming %s as a symbolic link", err, link)
			}
			assertFolderUnchanged(t, other, before)
		})
	}
}

// TestOpenRefusesALinkedRecordInsideTheDatabaseFolder covers a real db
// folder whose varve.db, or whose migration lock, is a symbolic link to a
// file in another folder. The open is refused and the other folder is
// unchanged.
func TestOpenRefusesALinkedRecordInsideTheDatabaseFolder(t *testing.T) {
	for _, entry := range []string{"varve.db", "varve.db.migrate.lock"} {
		for _, test := range homeOpens {
			t.Run(entry+"/"+test.name, func(t *testing.T) {
				other := otherRecordFolder(t)
				home := t.TempDir()
				t.Setenv("VARVE_HOME", home)
				databaseDirectory := filepath.Join(home, "db")
				if err := os.Mkdir(databaseDirectory, 0o700); err != nil {
					t.Fatal(err)
				}
				if entry != "varve.db" {
					copyRecord(t, filepath.Join(other, "varve.db"), filepath.Join(databaseDirectory, "varve.db"))
				}
				link := filepath.Join(databaseDirectory, entry)
				if err := os.Symlink(filepath.Join(other, entry), link); err != nil {
					t.Fatal(err)
				}
				before := snapshotFolder(t, other)

				err := openResolvedHome(test.open)
				if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "symbolic link") {
					t.Errorf("open through a linked %s = %v, want a refusal naming %s as a symbolic link", entry, err, link)
				}
				assertFolderUnchanged(t, other, before)
			})
		}
	}
}

// TestOpenRefusesAHardLinkedRecord covers a home whose db/varve.db is a
// hard link to a record in another folder. The open is refused, and the
// other record keeps its mode and bytes and its folder its entries.
func TestOpenRefusesAHardLinkedRecord(t *testing.T) {
	for _, test := range homeOpens {
		t.Run(test.name, func(t *testing.T) {
			other := otherRecordFolder(t)
			outside := filepath.Join(other, "varve.db")
			if err := os.Chmod(outside, 0o644); err != nil {
				t.Fatal(err)
			}
			home := t.TempDir()
			t.Setenv("VARVE_HOME", home)
			databaseDirectory := filepath.Join(home, "db")
			if err := os.Mkdir(databaseDirectory, 0o700); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(databaseDirectory, "varve.db")
			if err := os.Link(outside, link); err != nil {
				t.Fatal(err)
			}
			before := snapshotFolder(t, other)

			err := openResolvedHome(test.open)
			if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "hard links") {
				t.Errorf("open of a hard-linked record = %v, want a refusal naming %s as hard-linked", err, link)
			}
			info, err := os.Stat(outside)
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != 0o644 {
				t.Errorf("outside record's mode after the open = %v, want %v", mode, os.FileMode(0o644))
			}
			assertFolderUnchanged(t, other, before)
		})
	}
}

// TestFirstRunIgnoresADanglingFlatRecord covers a home with no db folder
// whose varve.db is a symbolic link that leads nowhere: there is no record
// to move, so the home resolves and the first open makes its record.
func TestFirstRunIgnoresADanglingFlatRecord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VARVE_HOME", home)
	if err := os.Symlink(filepath.Join(home, "missing"), filepath.Join(home, "varve.db")); err != nil {
		t.Fatal(err)
	}

	if _, err := ResolveHome(); err != nil {
		t.Fatalf("resolve a home with a dangling flat varve.db: %v, want no database to move", err)
	}
	if err := openResolvedHome(OpenBackend); err != nil {
		t.Fatalf("first open of a home with a dangling flat varve.db: %v", err)
	}
}

// TestOpenAcceptsAPlainHome opens a fresh home, and then the record the
// first open made, through both opens.
func TestOpenAcceptsAPlainHome(t *testing.T) {
	for _, test := range homeOpens {
		t.Run(test.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "home")
			t.Setenv("VARVE_HOME", home)

			if err := openResolvedHome(test.open); err != nil {
				t.Fatalf("first open of a fresh home: %v", err)
			}
			if err := openResolvedHome(OpenBackend); err != nil {
				t.Fatalf("write open of the home: %v", err)
			}
			if err := openResolvedHome(test.open); err != nil {
				t.Fatalf("open of the existing record: %v", err)
			}
			if _, err := os.Stat(filepath.Join(home, "db", "varve.db")); err != nil {
				t.Fatalf("record after the opens: %v", err)
			}
		})
	}
}

// otherRecordFolder returns a folder outside any home holding a valid
// record and nothing else, with mode 0755 so that a permission change shows.
func otherRecordFolder(t *testing.T) string {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	store, err := sqlite.Open(context.Background(), filepath.Join(other, "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(other, "varve.db.migrate.lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(other, 0o755); err != nil {
		t.Fatal(err)
	}

	return other
}

func copyRecord(t *testing.T, from, to string) {
	t.Helper()
	contents, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, contents, 0o600); err != nil {
		t.Fatal(err)
	}
}

// folderSnapshot is what an open must not change in a folder it was not
// given: its mode, the names in it and the bytes of its record.
type folderSnapshot struct {
	mode    os.FileMode
	entries []string
	record  []byte
}

func assertFolderUnchanged(t *testing.T, folder string, before folderSnapshot) {
	t.Helper()
	after := snapshotFolder(t, folder)
	if after.mode != before.mode {
		t.Errorf("linked folder's mode after the open = %v, want %v", after.mode, before.mode)
	}
	if !slices.Equal(after.entries, before.entries) {
		t.Errorf("linked folder after the open = %v, want %v", after.entries, before.entries)
	}
	if !bytes.Equal(after.record, before.record) {
		t.Error("linked folder's record changed")
	}
}

func snapshotFolder(t *testing.T, folder string) folderSnapshot {
	t.Helper()
	info, err := os.Stat(folder)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	record, err := os.ReadFile(filepath.Join(folder, "varve.db"))
	if err != nil {
		t.Fatal(err)
	}

	return folderSnapshot{mode: info.Mode(), entries: names, record: record}
}
