// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockNonblocking takes an exclusive or shared lock on the first byte of
// file without waiting, as every inventory lock does, even in an empty
// file. A lock another open file holds, or a listing child the file
// records that has not exited (checkChildOwner), is ErrLockHeld.
func lockNonblocking(file *os.File, exclusive bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}

	err := windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return ErrLockHeld
	}
	if err != nil {
		return err
	}

	if err := checkChildOwner(file); err != nil {
		return errors.Join(err, unlock(file))
	}
	return nil
}

func unlock(file *os.File) error {
	return windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &windows.Overlapped{})
}
