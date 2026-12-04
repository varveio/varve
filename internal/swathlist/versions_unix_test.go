// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathlist

import "syscall"

// sharedLockWait and exclusiveLockWait are the flock operations a refresh
// and a removal wait with (onLockWait).
const (
	sharedLockWait    = syscall.LOCK_SH
	exclusiveLockWait = syscall.LOCK_EX
)
