// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathtest

import (
	"os"
	"testing"
)

// DenyCoverageRead makes path unreadable until the test ends; it skips the
// test as root, which reads it all the same.
func DenyCoverageRead(t *testing.T, path string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 does not deny root")
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o700); err != nil {
			t.Error(err)
		}
	})
}

// AssertUnreadCoverage fails the test unless body reports coverage and
// unread_entries_only of unread, absent when unread is zero.
func AssertUnreadCoverage(t *testing.T, body map[string]any, coverage string, unread int64) {
	t.Helper()
	value, present := body["unread_entries_only"]
	if body["coverage"] != coverage || present != (unread > 0) || present && value != float64(unread) {
		t.Fatalf("coverage = %v, unread_entries_only = %v (present %t), want %s with %d (zero means absent)", body["coverage"], value, present, coverage, unread)
	}
}
