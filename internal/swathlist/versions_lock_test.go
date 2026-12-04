// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin || windows

package swathlist

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestLockVersionsLocksCompletedInventory(t *testing.T) {
	files := NewInventoryFiles(testDir(t), "bk_one", "inv_one")
	writeTestFile(t, files.OwnerPath(), "")

	lock, err := LockVersions(files.Folder())
	if err != nil {
		t.Fatalf("LockVersions for a completed inventory: %v", err)
	}
	defer lock.Close()

	other, err := LockVersions(files.Folder())
	if err != nil {
		t.Fatalf("second shared LockVersions: %v", err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLockVersionsDoesNotRecreateMissingOwner(t *testing.T) {
	files := NewInventoryFiles(testDir(t), "bk_one", "inv_one")
	if err := os.Mkdir(filepath.Dir(files.OwnerPath()), 0o700); err != nil {
		t.Fatal(err)
	}

	lock, err := LockVersions(files.Folder())
	if lock != nil {
		_ = lock.Close()
	}
	if _, statErr := os.Lstat(files.OwnerPath()); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("owner after LockVersions = %v, want not exist", statErr)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("LockVersions for a removed inventory = %v, want not exist", err)
	}
}
