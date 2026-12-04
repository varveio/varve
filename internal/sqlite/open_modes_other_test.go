// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package sqlite

import "testing"

// SQLite does not copy the record's mode to sidecars on these systems.
func checkReadOnlyModes(*testing.T, string) {}

// Restore the fixture's explicit WAL restriction before writing. The
// adapter leaves sidecar permissions as supplied by the filesystem.
func restoreWALBeforeWrite(restore func()) {
	restore()
}
