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
	"path/filepath"
	"syscall"
	"time"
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

func lockVersions(ctx context.Context, folder string, onLockWait func(int)) (*Lock, error) {
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	default:
	}
	path := InventoryFiles{dir: filepath.Dir(folder), id: filepath.Base(folder)}.OwnerPath()
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("open lock %s: %w", path, err)
		}
		return nil, fmt.Errorf("%w: open lock %s: %w", ErrVersionLock, path, err)
	}
	if err := lockSharedWaiting(ctx, file, onLockWait); err != nil {
		if ctx.Err() != nil && errors.Is(err, context.Cause(ctx)) {
			return nil, errors.Join(err, file.Close())
		}
		return nil, errors.Join(fmt.Errorf("%w: lock %s: %w", ErrVersionLock, path, err), file.Close())
	}

	held, err := file.Stat()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%w: stat lock %s: %w", ErrVersionLock, path, err), file.Close())
	}
	named, err := os.Lstat(path)
	if err == nil && !os.SameFile(held, named) {
		err = &fs.PathError{Op: "lock", Path: path, Err: fs.ErrNotExist}
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.Join(fmt.Errorf("lock %s: %w", path, err), file.Close())
		}
		return nil, errors.Join(fmt.Errorf("%w: lock %s: %w", ErrVersionLock, path, err), file.Close())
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
// where no refresh can write a version (LockVersions).
func lockOwner(storageFolder *os.Root, files InventoryFiles, onLockWait func(int)) (*Lock, error) {
	file, err := storageFolder.OpenFile(files.ownerName(), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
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
