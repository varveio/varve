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

// TestAFolderMovedAsideBetweenItsLookAndItsOpenIsNotAbsent moves a
// workspace's folder aside between its look and its open and puts a link
// in its place, to nothing or to the folder moved. Neither link is taken
// for the folder, and the folder, which may still be in use, is not said
// to be absent.
func TestAFolderMovedAsideBetweenItsLookAndItsOpenIsNotAbsent(t *testing.T) {
	for _, test := range []struct{ name, target string }{
		{"a link to nothing", "missing"},
		{"a link to the folder", "fs_one.aside"},
	} {
		t.Run(test.name, func(t *testing.T) {
			home, ops := movedAsideAtOpen(t, func(folder string) {
				testtemp.Symlink(t, test.target, folder)
			})
			requireNotRealFolder(t, inspectFolder(home, ops))
		})
	}
}

// movedAsideAtOpen makes the workspace fs_one in the home it returns, and
// returns workspaceOps that move its folder to fs_one.aside and run replace
// at its path between look and open.
func movedAsideAtOpen(t *testing.T, replace func(folder string)) (string, workspaceOps) {
	t.Helper()
	home := t.TempDir()
	workspace, err := OpenWorkspace(home, "inventories", "fs_one")
	if err != nil {
		t.Fatal(err)
	}
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}

	folder := filepath.Join(home, "inventories", "fs_one")
	ops := workspaceOps{
		beforeOpen: func(name string) {
			if name != "fs_one" {
				return
			}
			if err := os.Rename(folder, folder+".aside"); err != nil {
				t.Error(err)
				return
			}
			replace(folder)
		},
	}
	return home, ops
}

// inspectFolder is the error of inspecting the workspace fs_one in home.
func inspectFolder(home string, ops workspaceOps) error {
	inspected, err := ops.openWorkspace(home, "inventories", "fs_one", false)
	if err == nil {
		_ = inspected.Close()
	}
	return err
}

func requireNotRealFolder(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrNotRealFolder) || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("inspect a folder moved aside = %v, want ErrNotRealFolder and not fs.ErrNotExist", err)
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
