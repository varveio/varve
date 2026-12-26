// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathlist

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"syscall"
	"time"

	"github.com/varveio/varve/internal/localfs"
)

const versionLockRetry = 5 * time.Millisecond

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
// Waiting ends when ctx ends, returning context.Cause(ctx). Any other
// operational failure wraps ErrVersionLock.
func LockVersions(ctx context.Context, folder string) (*Lock, error) {
	return lockVersions(ctx, folder, nil)
}

// LockVersionsIn is LockVersions relative to the already-open listing home
// folder home without reopening home by path. rel is the slash-separated
// relative path of the inventory's run folder below home (for example
// "inventories/bk_xxx/inv_yyy"). The caller owns home and closes it.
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
	ownerName := InventoryFiles{id: id}.ownerName()
	displayPath := path.Join(dirRel, ownerName)
	storageRoot, err := OpenFolderIn(home, dirRel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("open lock %s: %w", displayPath, err)
		}
		return nil, fmt.Errorf("%w: open lock %s: %w", ErrVersionLock, displayPath, err)
	}
	defer storageRoot.Close()
	return lockVersionsInRoot(ctx, storageRoot, ownerName, displayPath, nil)
}

func lockVersions(ctx context.Context, folder string, onLockWait func(int)) (*Lock, error) {
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	default:
	}
	dir, ownerName := filepath.Dir(folder), InventoryFiles{id: filepath.Base(folder)}.ownerName()
	displayPath := filepath.Join(dir, ownerName)
	storageRoot, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("open lock %s: %w", displayPath, err)
		}
		return nil, fmt.Errorf("%w: open lock %s: %w", ErrVersionLock, displayPath, err)
	}
	defer storageRoot.Close()
	return lockVersionsInRoot(ctx, storageRoot, ownerName, displayPath, onLockWait)
}

func lockVersionsInRoot(ctx context.Context, storageRoot *os.Root, ownerName, displayPath string, onLockWait func(int)) (*Lock, error) {
	parent, err := localfs.FolderOf(storageRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: open lock %s: %w", ErrVersionLock, displayPath, err)
	}
	defer parent.Close()

	file, err := parent.OpenFile(ownerName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("open lock %s: %w", displayPath, err)
		}
		return nil, fmt.Errorf("%w: open lock %s: %w", ErrVersionLock, displayPath, err)
	}
	if err := lockSharedWaiting(ctx, file, onLockWait); err != nil {
		if ctx.Err() != nil && errors.Is(err, context.Cause(ctx)) {
			return nil, errors.Join(err, file.Close())
		}
		return nil, errors.Join(fmt.Errorf("%w: lock %s: %w", ErrVersionLock, displayPath, err), file.Close())
	}

	held, err := file.Stat()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%w: stat lock %s: %w", ErrVersionLock, displayPath, err), file.Close())
	}
	named, err := storageRoot.Lstat(ownerName)
	if err == nil && !os.SameFile(held, named) {
		err = &fs.PathError{Op: "lock", Path: displayPath, Err: fs.ErrNotExist}
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.Join(fmt.Errorf("lock %s: %w", displayPath, err), file.Close())
		}
		return nil, errors.Join(fmt.Errorf("%w: lock %s: %w", ErrVersionLock, displayPath, err), file.Close())
	}
	return &Lock{file: file}, nil
}

// lockSharedWaiting takes a shared flock on file, polling non-blocking with a
// single ticker so the wait ends promptly when ctx ends.
func lockSharedWaiting(ctx context.Context, file *os.File, onLockWait func(int)) error {
	if onLockWait != nil {
		onLockWait(syscall.LOCK_SH)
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
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		switch {
		case err == nil:
			if retry != nil {
				retry.Stop()
			}
			return nil
		case errors.Is(err, syscall.EINTR):
			continue
		case !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN):
			if retry != nil {
				retry.Stop()
			}
			return err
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

// lockOwner takes the inventory's owner lock exclusive, waiting while a
// folder refresh holds it, and returns it; nil when there is no lock file,
// where no refresh can write a version (LockVersions). It opens the lock file
// without following links or blocking on a named pipe.
func lockOwner(storageFolder *os.Root, files InventoryFiles, onLockWait func(int)) (*Lock, error) {
	parent, err := localfs.FolderOf(storageFolder)
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", files.ownerName(), err)
	}
	defer parent.Close()

	file, err := parent.OpenFile(files.ownerName())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", files.ownerName(), err)
	}
	if err := lockWaiting(file, syscall.LOCK_EX, onLockWait); err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", files.ownerName(), err), file.Close())
	}
	return &Lock{file: file}, nil
}

// lockWaiting takes the flock how on file, waiting while another open
// file holds a conflicting one.
func lockWaiting(file *os.File, how int, onLockWait func(int)) error {
	if onLockWait != nil {
		onLockWait(how)
	}
	for {
		err := syscall.Flock(int(file.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
