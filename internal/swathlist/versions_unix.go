// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathlist

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// LockVersions takes, shared, the owner lock of the managed inventory
// whose run folder is folder, waiting while another holds it exclusive,
// and returns it. Once the inventory's listing has ended, its owner lock
// guards the versions swath's refresh writes in the run folder and swath's
// pointer to one (CURRENT): a folder refresh holds it shared while swath
// writes a version, and while the pointer is moved to one published, and
// RemoveInventoryFiles holds it exclusive while it removes them, and
// removes the lock file before it lets go. A lock file that is missing, or
// that a removal removed while this waited, is an error matching
// fs.ErrNotExist: the inventory's files are being removed or are gone.
func LockVersions(folder string) (*Lock, error) {
	path := InventoryFiles{dir: filepath.Dir(folder), id: filepath.Base(folder)}.OwnerPath()
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", path, err)
	}
	if err := lockWaiting(file, syscall.LOCK_SH); err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", path, err), file.Close())
	}

	held, err := file.Stat()
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	named, err := os.Lstat(path)
	if err == nil && !os.SameFile(held, named) {
		err = &fs.PathError{Op: "lock", Path: path, Err: fs.ErrNotExist}
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", path, err), file.Close())
	}
	return &Lock{file: file}, nil
}

// lockOwner takes the inventory's owner lock exclusive, waiting while a
// folder refresh holds it, and returns it; nil when there is no lock file,
// where no refresh can write a version (LockVersions).
func lockOwner(storageFolder *os.Root, files InventoryFiles) (*Lock, error) {
	file, err := storageFolder.OpenFile(files.ownerName(), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", files.ownerName(), err)
	}
	if err := lockWaiting(file, syscall.LOCK_EX); err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", files.ownerName(), err), file.Close())
	}
	return &Lock{file: file}, nil
}

// lockWaiting takes the flock how on file, waiting while another open
// file holds a conflicting one.
func lockWaiting(file *os.File, how int) error {
	beforeLockWait(how)
	for {
		err := syscall.Flock(int(file.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
