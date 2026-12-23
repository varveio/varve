// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

func TestAFolderMovedAsideBetweenItsLookAndItsOpenIsNotAbsent(t *testing.T) {
	home := t.TempDir()
	workspace, err := OpenWorkspace(home, "inventories", "fs_one")
	if err != nil {
		t.Fatal(err)
	}
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}

	folder := filepath.Join(home, "inventories", "fs_one")
	betweenLookAndOpen = func(name string) {
		if name != "fs_one" {
			return
		}
		if err := os.Rename(folder, folder+".aside"); err != nil {
			t.Fatal(err)
		}
		testtemp.Symlink(t, "missing", folder)
	}
	t.Cleanup(func() { betweenLookAndOpen = func(string) {} })

	inspected, err := InspectWorkspace(home, "inventories", "fs_one")
	if err == nil {
		_ = inspected.Close()
	}
	if !errors.Is(err, ErrNotRealFolder) || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("inspect a folder moved aside for a dangling link = %v, want ErrNotRealFolder and not fs.ErrNotExist", err)
	}
}

func TestAttemptLogCollision(t *testing.T) {
	for _, entry := range []string{"regular", "symlink"} {
		t.Run(entry, func(t *testing.T) {
			home := t.TempDir()
			workspace, err := OpenWorkspace(home, "inventories", "fs_one")
			if err != nil {
				t.Fatal(err)
			}
			defer workspace.Close()
			files := NewInventoryFiles(filepath.Join(home, "inventories"), "fs_one", "inv_one")
			ownership, err := workspace.CreateOwnership(files)
			if err != nil {
				t.Fatal(err)
			}
			defer ownership.Release()

			target := files.LogPath(2)
			if entry == "symlink" {
				target = files.LogPath(1)
				testtemp.Symlink(t, filepath.Base(target), files.LogPath(2))
			}
			const contents = "previous attempt output\n"
			if err := os.WriteFile(target, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}

			child, err := workspace.StartInventory(files, 2, FilesystemListing(t.TempDir()), thisChild(t), ownership, 0)
			if child != nil {
				_ = child.Stop()
				<-child.Done()
				t.Error("launched child despite log collision")
			}
			if !errors.Is(err, fs.ErrExist) {
				t.Errorf("start error = %v, want fs.ErrExist", err)
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != contents {
				t.Errorf("existing log = %q, %v; want %q", got, err, contents)
			}
		})
	}
}
