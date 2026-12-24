// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package sqlite

import "testing"

// fullFolder skips the test: only Linux makes a small filesystem here.
func fullFolder(t *testing.T) string {
	t.Helper()

	t.Skip("needs a Linux tmpfs")
	return ""
}
