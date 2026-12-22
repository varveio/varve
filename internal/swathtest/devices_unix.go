// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathtest

import (
	"os"
	"syscall"
	"testing"
)

// OtherDevices reports whether two paths are on different devices.
func OtherDevices(t *testing.T, one, two string) bool {
	t.Helper()
	first, err := os.Stat(one)
	if err != nil {
		return false
	}
	second, err := os.Stat(two)
	if err != nil {
		return false
	}
	a, ok := first.Sys().(*syscall.Stat_t)
	b, okToo := second.Sys().(*syscall.Stat_t)
	return ok && okToo && a.Dev != b.Dev
}
