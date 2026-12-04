// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import "testing"

// onDisk is used by tests that assert the Unix allocated-block metric.
func onDisk(t *testing.T, _ ...string) int64 {
	t.Helper()
	t.Skip("allocated-block assertions require Unix")
	return 0
}
