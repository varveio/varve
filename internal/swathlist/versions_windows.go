// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// LockVersions takes the completed inventory's shared owner lock until the
// refresh finishes writing its version. A removed owner is fs.ErrNotExist.
func LockVersions(folder string) (*Lock, error) {
	files := InventoryFiles{dir: filepath.Dir(folder), id: filepath.Base(folder)}
	root, err := os.OpenRoot(files.dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrVersionLock, err)
	}
	defer root.Close()

	lock, err := lockVersionOwner(root, files.ownerName(), false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", ErrVersionLock, err)
	}
	return lock, err
}

// lockOwner excludes refreshes while removal prunes the inventory's versions.
func lockOwner(root *os.Root, files InventoryFiles) (*Lock, error) {
	lock, err := lockVersionOwner(root, files.ownerName(), true)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return lock, err
}

// lockVersionOwner waits on the owner byte used by the listing and removal.
// A rooted Windows open shares deletion, so removal can unlink the owner
// before releasing the lock. A waiter must then reject its stale handle.
func lockVersionOwner(root *os.Root, name string, exclusive bool) (*Lock, error) {
	named, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !named.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "lock", Path: name, Err: fs.ErrInvalid}
	}

	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	held, err := file.Stat()
	if err == nil && !os.SameFile(held, named) {
		err = &fs.PathError{Op: "lock", Path: name, Err: fs.ErrNotExist}
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}

	var flags uint32
	if exclusive {
		flags = windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	beforeLockWait(int(flags))
	if err := windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, &windows.Overlapped{}); err != nil {
		return nil, errors.Join(&fs.PathError{Op: "lock", Path: name, Err: err}, file.Close())
	}
	lock := &Lock{file: file}

	named, err = root.Lstat(name)
	if err == nil && !os.SameFile(held, named) {
		err = &fs.PathError{Op: "lock", Path: name, Err: fs.ErrNotExist}
	}
	if err == nil {
		err = checkChildOwner(file)
	}
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return lock, nil
}
