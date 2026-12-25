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
	err = clearCurrent(ctx, run)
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

// clearCurrent reads the expected CURRENT digest through the held run folder
// without following links or blocking on a named pipe, and clears the pointer
// through run. Swath checks the digest against the held directory before
// clearing a valid pointer and handles malformed pointers and read errors
// there. Note: upstream swath's ClearCurrentIn and PruneIn open subdirectories
// via dataset.openOwnDir (plain os.Root.OpenRoot) rather than O_DIRECTORY.
func clearCurrent(ctx context.Context, run *os.Root) error {
	current := ""
	if raw, err := readRunFile(run, "CURRENT", 65); err == nil && len(raw) == 65 && raw[64] == '\n' {
		if digest := string(raw[:64]); isLowerHex64(digest) {
			current = digest
		}
	}
	return refresh.ClearCurrentIn(ctx, run, current)
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
