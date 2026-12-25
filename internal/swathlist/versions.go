// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin || windows

package swathlist

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/varveio/swath/refresh"
)

// pruneVersions removes, from the run folder of the inventory files names
// in its storage's folder, swath's snapshot pointer (CURRENT), which only
// a refresh of the inventory wrote and which no record names now, valid or
// not (clearCurrent), and then every version swath's refresh wrote there,
// keeping none (refresh.PruneIn, which also removes the folders it
// empties), so that what is left is the listing as swath first wrote it.
// It holds the inventory's owner lock exclusive from before the pointer is
// removed, so that no refresh writes a version or the pointer meanwhile
// (LockVersions), and returns that lock, nil when there is no lock file,
// for the caller to close once it has removed the lock file. A run folder
// that holds no manifest file has no version: a refresh builds each
// version on that listing. A failure returns no lock.
func pruneVersions(ctx context.Context, storageFolder, run *os.Root, files InventoryFiles, ops cleanupOps) (*Lock, error) {
	info, err := run.Lstat(manifestName)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	lock, err := lockOwner(storageFolder, files, ops.onLockWait)
	if err != nil {
		return nil, err
	}
	pruneFn := ops.prune
	if pruneFn == nil {
		pruneFn = refresh.PruneIn
	}
	err = clearCurrent(ctx, files.Folder(), run)
	if err == nil {
		err = pruneFn(ctx, run, nil)
	}
	if err != nil {
		err = fmt.Errorf("remove the inventory's versions: %w", err)
		if lock != nil {
			err = errors.Join(err, lock.Close())
		}
		return nil, err
	}
	return lock, nil
}

// clearCurrent reads the expected CURRENT digest by name and clears the
// pointer through the held run. Swath checks the digest against the held
// directory before clearing a valid pointer and handles malformed pointers
// and read errors there.
func clearCurrent(ctx context.Context, folder string, run *os.Root) error {
	current, err := refresh.Current(ctx, folder)
	if err != nil {
		current = ""
	}
	return refresh.ClearCurrentIn(ctx, run, current)
}
