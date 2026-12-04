// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package sqlite

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpenRefusesAJunctionRecordFolder covers a record folder that is a
// junction to a folder holding a record: every open refuses it, naming the
// junction, as Unix refuses a symbolic link, and opens nothing through it.
func TestOpenRefusesAJunctionRecordFolder(t *testing.T) {
	other := filepath.Join(t.TempDir(), "other")
	createWindowsRecord(t, filepath.Join(other, "varve.db"))
	link := filepath.Join(t.TempDir(), "db")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, other).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, output)
	}
	path := filepath.Join(link, "varve.db")

	for name, open := range windowsRecordOpens {
		err := open(path)
		if err == nil || !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "symbolic link") {
			t.Errorf("%s in a junction folder = %v, want a refusal naming %s as a link", name, err, link)
		}
	}
	if _, err := os.Lstat(filepath.Join(other, "varve.db.migrate.lock")); !os.IsNotExist(err) {
		t.Errorf("migration lock beside the junction's target: %v, want none", err)
	}
}

// TestOpenRefusesAHardLinkedRecordOnWindows checks that each open refuses
// the record and its sidecars when they have a second hard link.
func TestOpenRefusesAHardLinkedRecordOnWindows(t *testing.T) {
	for _, suffix := range append([]string{""}, recordEntrySuffixes...) {
		for name, open := range windowsRecordOpens {
			t.Run("varve.db"+suffix+"/"+name, func(t *testing.T) {
				outside := filepath.Join(t.TempDir(), "other", "varve.db")
				createWindowsRecord(t, outside)
				path := filepath.Join(t.TempDir(), "varve.db")
				if suffix != "" {
					createWindowsRecord(t, path)
				}
				entry := path + suffix
				if err := os.Link(outside, entry); err != nil {
					t.Fatal(err)
				}

				err := open(path)
				if err == nil || !strings.Contains(err.Error(), entry) || !strings.Contains(err.Error(), "hard links") {
					t.Errorf("%s of a hard-linked entry = %v, want a refusal naming %s as hard-linked", name, err, entry)
				}
			})
		}
	}
}

// windowsRecordOpens are the three record open modes, each closing any
// store it opens.
var windowsRecordOpens = map[string]func(string) error{
	"Open": func(path string) error {
		store, err := Open(context.Background(), path)
		return closeWindowsStore(store, err)
	},
	"OpenRead": func(path string) error {
		store, _, err := OpenRead(context.Background(), path)
		return closeWindowsStore(store, err)
	},
	"OpenExisting": func(path string) error {
		store, err := OpenExisting(context.Background(), path)
		return closeWindowsStore(store, err)
	},
}

// createWindowsRecord makes a valid record at path, closes it and removes
// its migration lock, so that the folder holds the record alone.
func createWindowsRecord(t *testing.T, path string) {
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

func closeWindowsStore(store *Store, err error) error {
	if err != nil || store == nil {
		return err
	}

	return store.Close()
}
