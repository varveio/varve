// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import "testing"

// openInventoryTestRecord opens a new record in a temporary home and
// returns it with that home.
func openInventoryTestRecord(t *testing.T) (*v1Record, Home) {
	t.Helper()
	record := openV1Record(t)
	return record, record.home
}
