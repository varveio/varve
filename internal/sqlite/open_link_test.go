// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// linkedOpens are the three ways to open a record, each closing the store
// it opens.
var linkedOpens = []struct {
	name string
	open func(context.Context, string) error
}{
	{name: "Open", open: func(ctx context.Context, path string) error {
		store, err := Open(ctx, path)
		return closeOpened(store, err)
	}},
	{name: "OpenRead", open: func(ctx context.Context, path string) error {
		store, _, err := OpenRead(ctx, path)
		return closeOpened(store, err)
	}},
	{name: "OpenExisting", open: func(ctx context.Context, path string) error {
		store, err := OpenExisting(ctx, path)
		return closeOpened(store, err)
	}},
}

// recordEntries are the record and the entries an open keeps beside it.
var recordEntries = []string{"varve.db", "varve.db.migrate.lock", "varve.db-wal", "varve.db-shm", "varve.db-journal"}

// TestOpenRefusesALinkedRecordEntry covers a record folder in which the
// record, its migration lock, or a file SQLite keeps beside it is a
// symbolic link into another folder. Every open is refused before it opens,
// locks or changes the permission of anything, and the other folder keeps
// its entries and its record's bytes.
func TestOpenRefusesALinkedRecordEntry(t *testing.T) {
	for _, entry := range recordEntries {
		for _, test := range linkedOpens {
			t.Run(entry+"/"+test.name, func(t *testing.T) {
				other := filepath.Join(t.TempDir(), "other")
				writeRecord(t, filepath.Join(other, "varve.db"))
				directory := filepath.Join(t.TempDir(), "db")
				path := filepath.Join(directory, "varve.db")
				if entry == "varve.db" {
					if err := os.Mkdir(directory, 0o700); err != nil {
						t.Fatal(err)
					}
				} else {
					writeRecord(t, path)
				}
				link := filepath.Join(directory, entry)
				if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(other, entry), link); err != nil {
					t.Fatal(err)
				}
				before := listFolder(t, other)
				record := readFile(t, filepath.Join(other, "varve.db"))

				err := test.open(context.Background(), path)
				if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "symbolic link") {
					t.Errorf("open with a linked %s = %v, want a refusal naming %s as a symbolic link", entry, err, link)
				}
				if after := listFolder(t, other); !slices.Equal(after, before) {
					t.Errorf("linked folder after the open = %v, want %v", after, before)
				}
				if after := readFile(t, filepath.Join(other, "varve.db")); !bytes.Equal(after, record) {
					t.Error("linked folder's record changed")
				}
			})
		}
	}
}

// TestOpenRefusesAHardLinkedRecordEntry covers a record folder in which
// the record, its migration lock, or a file SQLite keeps beside it is a
// hard link to a record in another folder. Every open is refused before it
// opens, locks or changes the permission of anything, and the other
// record keeps its mode and bytes.
func TestOpenRefusesAHardLinkedRecordEntry(t *testing.T) {
	for _, entry := range recordEntries {
		for _, test := range linkedOpens {
			t.Run(entry+"/"+test.name, func(t *testing.T) {
				outside := filepath.Join(t.TempDir(), "other", "varve.db")
				writeRecord(t, outside)
				if err := os.Chmod(outside, 0o644); err != nil {
					t.Fatal(err)
				}
				directory := filepath.Join(t.TempDir(), "db")
				path := filepath.Join(directory, "varve.db")
				if entry == "varve.db" {
					if err := os.Mkdir(directory, 0o700); err != nil {
						t.Fatal(err)
					}
				} else {
					writeRecord(t, path)
				}
				link := filepath.Join(directory, entry)
				if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				if err := os.Link(outside, link); err != nil {
					t.Fatal(err)
				}
				record := readFile(t, outside)

				err := test.open(context.Background(), path)
				if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "hard links") {
					t.Errorf("open with a hard-linked %s = %v, want a refusal naming %s as hard-linked", entry, err, link)
				}
				assertMode(t, outside, 0o644)
				if after := readFile(t, outside); !bytes.Equal(after, record) {
					t.Error("outside record changed")
				}
			})
		}
	}
}

// TestOpenRefusesALinkedRecordFolder covers a record folder that is itself
// a symbolic link: Open refuses it before changing its permission.
func TestOpenRefusesALinkedRecordFolder(t *testing.T) {
	other := filepath.Join(t.TempDir(), "other")
	writeRecord(t, filepath.Join(other, "varve.db"))
	if err := os.Chmod(other, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "db")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	before := listFolder(t, other)

	store, err := Open(context.Background(), filepath.Join(link, "varve.db"))
	err = closeOpened(store, err)
	if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("Open in a linked folder = %v, want a refusal naming %s as a symbolic link", err, link)
	}
	assertMode(t, other, 0o755)
	if after := listFolder(t, other); !slices.Equal(after, before) {
		t.Errorf("linked folder after the open = %v, want %v", after, before)
	}
}

func closeOpened(store *Store, err error) error {
	if err != nil || store == nil {
		return err
	}

	return store.Close()
}

// writeRecord makes a valid record at path, closes it and removes its
// migration lock, so that the folder holds the record alone.
func writeRecord(t *testing.T, path string) {
	t.Helper()
	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path + ".migrate.lock"); err != nil {
		t.Fatal(err)
	}
}

func listFolder(t *testing.T, folder string) []string {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return contents
}
