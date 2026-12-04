// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package swathlist

import (
	"errors"
	"os"
	"syscall"
)

// lockNonblocking takes an exclusive or shared lock on file without waiting,
// returning ErrLockHeld when another open file holds a conflicting lock.
func lockNonblocking(file *os.File, exclusive bool) error {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}

	for {
		err := syscall.Flock(int(file.Fd()), how|syscall.LOCK_NB)
		if errors.Is(err, syscall.EINTR) {
			continue
		}

		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ErrLockHeld
		}

		return err
	}
}

// Unix releases flock when the last descriptor closes. Explicitly unlocking
// a shared open file would release it for the inherited descriptor too.
func unlock(_ *os.File) error { return nil }
