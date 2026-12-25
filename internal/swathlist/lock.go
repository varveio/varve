// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/varveio/varve/internal/localfs"
)

const patchPartsFolder = "patches"

// IsPatchPartPath reports whether name has the Swath refresh patch part form
// under the patch parts folder with a 64-digit lowercase hex digest and
// .parquet suffix.
func IsPatchPartPath(name string) bool {
	part, found := strings.CutPrefix(name, patchPartsFolder+"/")
	digest, parquet := strings.CutSuffix(part, ".parquet")
	if !found || !parquet || len(digest) != 64 {
		return false
	}
	for _, c := range digest {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ErrLockHeld reports a lock another open file holds, in this process or another.
var ErrLockHeld = errors.New("lock held")

// ErrVersionLock reports an operational failure acquiring a version lock:
// LockVersions reports so any failure other than a missing lock file or context end.
var ErrVersionLock = errors.New("cannot lock the inventory for a version")

// ErrNoVersions reports a platform where swath refresh does not write
// inventory versions.
var ErrNoVersions = errors.New("an inventory takes versions on Linux, macOS and Windows only")

// Lock holds a shared or exclusive lock on one inventory lock file. On Unix, an
// inherited descriptor keeps the lock held until the last descriptor closes.
type Lock struct {
	file *os.File
}

// CreateLock creates and exclusively locks a new file at path. Unix uses
// owner-only mode bits. Windows inherits permissions from the inventory folder.
// An existing file is an error, so inventories never share a lock file.
func CreateLock(path string) (*Lock, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create lock %s: %w", path, err)
	}

	if err := lockNonblocking(file, true); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}

	return &Lock{file: file}, nil
}

// ProbeLock reports whether an exclusive lock is held at path. It opens
// the file without creating it, following links, or blocking on a named pipe,
// tries a shared lock without waiting, and closes it at once. A missing file
// is an error matching fs.ErrNotExist, never a free lock.
func ProbeLock(path string) (bool, error) {
	parent, err := localfs.OpenFolder(filepath.Dir(path))
	if err != nil {
		return false, fmt.Errorf("open lock %s: %w", path, err)
	}
	defer parent.Close()

	file, err := parent.OpenFile(filepath.Base(path))
	if err != nil {
		return false, fmt.Errorf("open lock %s: %w", path, err)
	}
	defer file.Close()
	return probe(file)
}

// probe reports whether an exclusive lock is held on the open file, as
// ProbeLock does.
func probe(file *os.File) (bool, error) {
	err := lockNonblocking(file, false)
	if errors.Is(err, ErrLockHeld) {
		return true, nil
	}

	if err != nil {
		return false, fmt.Errorf("probe lock %s: %w", file.Name(), err)
	}

	if err := unlock(file); err != nil {
		return false, fmt.Errorf("release probe lock %s: %w", file.Name(), err)
	}
	return false, nil
}

// Close closes this process's handle to the lock.
func (lock *Lock) Close() error {
	unlockErr := unlock(lock.file)
	closeErr := lock.file.Close()
	if unlockErr != nil {
		return errors.Join(unlockErr, closeErr)
	}
	return closeErr
}
