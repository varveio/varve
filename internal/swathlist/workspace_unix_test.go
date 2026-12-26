// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathlist

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

// TestAFolderReplacedWithAPipeAtItsOpenIsNotWaitedOn puts a named pipe
// that nothing writes to in a workspace's folder's place between its look
// and its open: the open does not wait on it, and the folder is not said
// to be absent.
func TestAFolderReplacedWithAPipeAtItsOpenIsNotWaitedOn(t *testing.T) {
	home, ops := movedAsideAtOpen(t, func(folder string) {
		if err := syscall.Mkfifo(folder, 0o600); err != nil {
			t.Error(err)
		}
	})
	done := make(chan error, 1)
	go func() { done <- inspectFolder(home, ops) }()
	select {
	case err := <-done:
		requireNotRealFolder(t, err)
	case <-time.After(waitLimit):
		t.Errorf("the open did not return within %s", waitLimit)
		// Holding both ends of the pipe lets the open that waits on it go.
		pipe, err := os.OpenFile(filepath.Join(home, "inventories", "fs_one"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		<-done
		_ = pipe.Close()
	}
}

// TestOwnerLockRefusesPipeAndInRootSymlink verifies that owner and supervisor
// lock opens never block on a FIFO and never follow a symlink inside the
// workspace across ProbeOwner, AcquireOwnership, LockVersions, ProbeLock,
// RemoveInventoryFiles, and RemoveCopiedInventory.
func TestOwnerLockRefusesPipeAndInRootSymlink(t *testing.T) {
	runBounded := func(t *testing.T, label string, fn func() error) error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- fn() }()
		select {
		case err := <-done:
			return err
		case <-time.After(waitLimit):
			t.Fatalf("%s blocked for %s", label, waitLimit)
			return nil
		}
	}

	for _, kind := range []string{"fifo", "symlink-in-root"} {
		t.Run(kind, func(t *testing.T) {
			home := testDir(t)
			inventories := filepath.Join(home, "inventories")
			files := NewInventoryFiles(inventories, "fs_one", "inv_one")
			if err := os.MkdirAll(files.Folder(), 0o700); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(files.Folder(), manifestName), testListingManifest)

			storageDir := filepath.Dir(files.OwnerPath())
			innocent := filepath.Join(storageDir, "innocent.lock")
			writeTestFile(t, innocent, "keep")

			// Put a symlink to innocent (inside storageDir) or a FIFO at owner lock.
			if kind == "fifo" {
				if err := syscall.Mkfifo(files.OwnerPath(), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Symlink("innocent.lock", files.OwnerPath()); err != nil {
					t.Fatal(err)
				}
			}

			ws, err := InspectWorkspace(home, "inventories", "fs_one")
			if err != nil {
				t.Fatal(err)
			}
			defer ws.Close()

			if err := runBounded(t, "ProbeOwner", func() error {
				_, err := ws.ProbeOwner(files)
				return err
			}); err == nil {
				t.Errorf("ProbeOwner on %s succeeded, want refusal", kind)
			}

			if err := runBounded(t, "AcquireOwnership", func() error {
				owned, err := ws.AcquireOwnership(files)
				if owned != nil {
					_ = owned.Release()
				}
				return err
			}); err == nil {
				t.Errorf("AcquireOwnership on %s succeeded, want refusal", kind)
			}

			if err := runBounded(t, "ProbeLock", func() error {
				_, err := ProbeLock(files.OwnerPath())
				return err
			}); err == nil {
				t.Errorf("ProbeLock on %s succeeded, want refusal", kind)
			}

			if err := runBounded(t, "LockVersions", func() error {
				lock, err := LockVersions(t.Context(), files.Folder())
				if lock != nil {
					_ = lock.Close()
				}
				return err
			}); !errors.Is(err, ErrVersionLock) {
				t.Errorf("LockVersions on %s = %v, want ErrVersionLock", kind, err)
			}

			if err := runBounded(t, "RemoveInventoryFiles", func() error {
				return RemoveInventoryFiles(t.Context(), files, 1)
			}); err == nil {
				t.Errorf("RemoveInventoryFiles with %s owner lock succeeded, want refusal", kind)
			}

			if err := runBounded(t, "RemoveCopiedInventory", func() error {
				return RemoveCopiedInventory(files)
			}); err == nil {
				t.Errorf("RemoveCopiedInventory with %s owner lock succeeded, want refusal", kind)
			}

			// The in-root symlink target must remain untouched.
			if got, err := os.ReadFile(innocent); err != nil || string(got) != "keep" {
				t.Errorf("innocent file = %q, %v; want %q", got, err, "keep")
			}
		})
	}
}

// TestRemovalRunFolderRefusesPipeAndInRootSymlink verifies that openFolder and
// removal paths never block on a FIFO standing in for a run folder and never
// follow a relative symlink pointing to another directory inside the root.
func TestRemovalRunFolderRefusesPipeAndInRootSymlink(t *testing.T) {
	home := testDir(t)
	inventories := filepath.Join(home, "inventories")
	storageDir := filepath.Join(inventories, "fs_one")
	if err := os.MkdirAll(storageDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Put a FIFO where a managed inventory run folder belongs.
	pipeFiles := NewInventoryFiles(inventories, "fs_one", "inv_pipe")
	if err := syscall.Mkfifo(pipeFiles.Folder(), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- RemoveInventoryFiles(t.Context(), pipeFiles, 1) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RemoveInventoryFiles on FIFO run folder = %v, want nil (non-folder skipped)", err)
		}
	case <-time.After(waitLimit):
		t.Fatalf("RemoveInventoryFiles blocked on FIFO run folder")
	}

	// openFolder directly refuses both a FIFO and an in-root symlink.
	other := NewInventoryFiles(inventories, "fs_one", "inv_real")
	writeTestListing(t, other, 1)
	otherBefore := testTree(t, other.Folder())

	linkFiles := NewInventoryFiles(inventories, "fs_one", "inv_link")
	if err := os.Symlink("inv_real", linkFiles.Folder()); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(storageDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, name := range []string{"inv_pipe", "inv_link"} {
		if child, err := openFolder(root, name); !errors.Is(err, errNotOwnFolder) {
			if child != nil {
				_ = child.Close()
			}
			t.Errorf("openFolder(%q) = %v, want errNotOwnFolder", name, err)
		}
	}
	if err := RemoveInventoryFiles(t.Context(), linkFiles, 1); err != nil {
		t.Fatalf("RemoveInventoryFiles on in-root symlink = %v", err)
	}
	if after := testTree(t, other.Folder()); !slices.Equal(after, otherBefore) {
		t.Fatalf("in-root symlink target was modified: got %q, want %q", after, otherBefore)
	}
}
