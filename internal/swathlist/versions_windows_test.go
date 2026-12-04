// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import "golang.org/x/sys/windows"

// sharedLockWait and exclusiveLockWait are the LockFileEx flags a refresh
// and a removal wait with (onLockWait).
const (
	sharedLockWait    = 0
	exclusiveLockWait = windows.LOCKFILE_EXCLUSIVE_LOCK
)
