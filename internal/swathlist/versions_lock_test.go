// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin || windows

package swathlist

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/testtemp"
)

func TestLockVersionsLocksCompletedInventory(t *testing.T) {
	files := NewInventoryFiles(testDir(t), "bk_one", "inv_one")
	writeTestFile(t, files.OwnerPath(), "")

	lock, err := LockVersions(t.Context(), files.Folder())
	if err != nil {
		t.Fatalf("LockVersions for a completed inventory: %v", err)
	}
	defer lock.Close()

	other, err := LockVersions(t.Context(), files.Folder())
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

	lock, err := LockVersions(t.Context(), files.Folder())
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

func TestLockVersionsHonorsContextAndReleasesWhenUnlocked(t *testing.T) {
	files := NewInventoryFiles(testDir(t), "bk_one", "inv_one")
	if err := os.MkdirAll(filepath.Dir(files.OwnerPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	exclusive, err := CreateLock(files.OwnerPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if exclusive != nil {
			_ = exclusive.Close()
		}
	}()

	// A held lock and an ended context return the context's cause promptly.
	cause := errors.New("wait stopped")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancelTimer := time.AfterFunc(25*time.Millisecond, func() { cancel(cause) })
	defer cancelTimer.Stop()
	done := make(chan error, 1)
	go func() {
		lock, err := LockVersions(ctx, files.Folder())
		if lock != nil {
			_ = lock.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, cause) {
			t.Fatalf("LockVersions with canceled context = %v, want %v", err, cause)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("LockVersions did not stop when context was canceled")
	}

	// Releasing the exclusive lock lets a waiting LockVersions succeed.
	acquired := make(chan error, 1)
	go func() {
		lock, err := LockVersions(t.Context(), files.Folder())
		if err == nil {
			err = lock.Close()
		}
		acquired <- err
	}()
	wait := time.NewTimer(20 * time.Millisecond)
	defer wait.Stop()
	select {
	case err := <-acquired:
		t.Fatalf("LockVersions acquired before exclusive release: %v", err)
	case <-wait.C:
	}
	if err := exclusive.Close(); err != nil {
		t.Fatal(err)
	}
	exclusive = nil
	select {
	case err := <-acquired:
		if err != nil {
			t.Fatalf("LockVersions after exclusive unlock = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("LockVersions did not acquire lock after release")
	}
}

func TestLockVersionsOperationalFailureIsErrVersionLock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix symlink to trigger O_NOFOLLOW ELOOP")
	}
	files := NewInventoryFiles(testDir(t), "bk_one", "inv_one")
	if err := os.MkdirAll(filepath.Dir(files.OwnerPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(testDir(t), "target")
	writeTestFile(t, target, "")
	if err := os.Symlink(target, files.OwnerPath()); err != nil {
		t.Fatal(err)
	}

	lock, err := LockVersions(t.Context(), files.Folder())
	if lock != nil {
		_ = lock.Close()
	}
	if !errors.Is(err, ErrVersionLock) {
		t.Fatalf("LockVersions on symlink owner = %v, want ErrVersionLock", err)
	}
}

func TestLockVersionsInStaysBoundAfterRename(t *testing.T) {
	base := testDir(t)
	homeDir := filepath.Join(base, "home")
	movedDir := filepath.Join(base, "home-moved")
	decoyDir := filepath.Join(base, "decoy")
	for _, dir := range []string{homeDir, decoyDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	realFiles := NewInventoryFiles(filepath.Join(homeDir, "inventories"), "bk_one", "inv_one")
	decoyFiles := NewInventoryFiles(filepath.Join(decoyDir, "inventories"), "bk_one", "inv_one")
	writeTestFile(t, realFiles.OwnerPath(), "")
	writeTestFile(t, decoyFiles.OwnerPath(), "")

	held, err := localfs.OpenFolder(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	// Hold an exclusive lock on the decoy's owner file so any redirection into
	// decoyDir would block LockVersionsIn instead of succeeding immediately.
	decoyLock, err := CreateLock(decoyFiles.OwnerPath())
	if err != nil {
		// Owner file already exists; remove and create exclusively.
		if err := os.Remove(decoyFiles.OwnerPath()); err != nil {
			t.Fatal(err)
		}
		decoyLock, err = CreateLock(decoyFiles.OwnerPath())
		if err != nil {
			t.Fatal(err)
		}
	}
	defer decoyLock.Close()

	if err := os.Rename(homeDir, movedDir); err != nil {
		t.Fatalf("rename homeDir: %v", err)
	}
	testtemp.DirectoryLink(t, decoyDir, homeDir)

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	lock, err := LockVersionsIn(ctx, held, "inventories/bk_one/inv_one")
	if err != nil {
		t.Fatalf("LockVersionsIn after home rename = %v", err)
	}
	defer lock.Close()

	// Verify the lock is held on movedDir's owner file by checking ProbeLock
	// reports exclusive contention when we try to acquire an exclusive lock.
	movedOwner := NewInventoryFiles(filepath.Join(movedDir, "inventories"), "bk_one", "inv_one").OwnerPath()
	f, err := os.OpenFile(movedOwner, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := lockNonblocking(f, true); !errors.Is(err, ErrLockHeld) {
		t.Fatalf("exclusive lock on moved owner while LockVersionsIn held = %v, want ErrLockHeld", err)
	}
}
