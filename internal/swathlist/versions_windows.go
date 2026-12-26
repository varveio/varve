// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/localfs"
)

const versionLockRetry = 5 * time.Millisecond

// LockVersions takes the completed inventory's shared owner lock until the
// refresh finishes writing its version. A removed owner is fs.ErrNotExist,
// waiting ends when ctx ends, and any other failure wraps ErrVersionLock.
func LockVersions(ctx context.Context, folder string) (*Lock, error) {
	return lockVersions(ctx, folder, nil)
}

// LockVersionsIn is LockVersions relative to the already-open listing home
// folder home without reopening home by path. rel is the slash-separated
// relative path of the inventory's run folder below home. The caller owns home
// and closes it.
func LockVersionsIn(ctx context.Context, home *localfs.Folder, rel string) (*Lock, error) {
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	default:
	}
	if !fs.ValidPath(rel) || rel == "." {
		return nil, fmt.Errorf("%w: invalid inventory path %q", ErrVersionLock, rel)
	}
	dirRel, id := path.Dir(rel), path.Base(rel)
	if dirRel == "." || id == "." {
		return nil, fmt.Errorf("%w: invalid inventory path %q", ErrVersionLock, rel)
	}
	root, err := OpenFolderIn(home, dirRel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrVersionLock, err)
	}
	defer root.Close()

	lock, err := lockVersionOwner(ctx, root, InventoryFiles{id: id}.ownerName(), false, nil)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !(ctx.Err() != nil && errors.Is(err, context.Cause(ctx))) {
		return nil, fmt.Errorf("%w: %w", ErrVersionLock, err)
	}
	return lock, err
}

func lockVersions(ctx context.Context, folder string, onLockWait func(int)) (*Lock, error) {
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	default:
	}
	files := InventoryFiles{dir: filepath.Dir(folder), id: filepath.Base(folder)}
	root, err := os.OpenRoot(files.dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrVersionLock, err)
	}
	defer root.Close()

	lock, err := lockVersionOwner(ctx, root, files.ownerName(), false, onLockWait)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !(ctx.Err() != nil && errors.Is(err, context.Cause(ctx))) {
		return nil, fmt.Errorf("%w: %w", ErrVersionLock, err)
	}
	return lock, err
}

// lockOwner excludes refreshes while removal prunes the inventory's versions.
func lockOwner(root *os.Root, files InventoryFiles, onLockWait func(int)) (*Lock, error) {
	lock, err := lockVersionOwner(nil, root, files.ownerName(), true, onLockWait)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return lock, err
}

// lockVersionOwner waits on the owner byte used by the listing and removal.
// A rooted Windows open shares deletion, so removal can unlink the owner
// before releasing the lock. A waiter must then reject its stale handle.
func lockVersionOwner(ctx context.Context, root *os.Root, name string, exclusive bool, onLockWait func(int)) (*Lock, error) {
	parent, err := localfs.FolderOf(root)
	if err != nil {
		return nil, err
	}
	defer parent.Close()

	file, err := parent.OpenFile(name)
	if err != nil {
		return nil, err
	}
	held, err := file.Stat()
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}

	var flags uint32
	if exclusive {
		flags = windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if onLockWait != nil {
		onLockWait(int(flags))
	}
	if err := lockWindowsOwner(ctx, file, name, flags); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	lock := &Lock{file: file}

	named, err := root.Lstat(name)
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

func lockWindowsOwner(ctx context.Context, file *os.File, name string, flags uint32) error {
	if ctx == nil {
		if err := windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, &windows.Overlapped{}); err != nil {
			return &fs.PathError{Op: "lock", Path: name, Err: err}
		}
		return nil
	}
	var retry *time.Ticker
	for {
		select {
		case <-ctx.Done():
			if retry != nil {
				retry.Stop()
			}
			return context.Cause(ctx)
		default:
		}
		err := windows.LockFileEx(windows.Handle(file.Fd()), flags|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
		if err == nil {
			if retry != nil {
				retry.Stop()
			}
			return nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			if retry != nil {
				retry.Stop()
			}
			return &fs.PathError{Op: "lock", Path: name, Err: err}
		}
		if retry == nil {
			retry = time.NewTicker(versionLockRetry)
		}
		select {
		case <-ctx.Done():
			retry.Stop()
			return context.Cause(ctx)
		case <-retry.C:
		}
	}
}
