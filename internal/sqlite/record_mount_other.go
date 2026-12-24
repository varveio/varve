// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package sqlite

// mountedAlone cannot tell here whether the record is itself a mount point.
func mountedAlone(path string) bool {
	return false
}
