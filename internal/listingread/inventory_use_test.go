// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// inventoryInUseRecord is a Filesystem work with paths registered, and a
// listing of its root made elsewhere imported and not in use.
func inventoryInUseRecord(t *testing.T, paths ...string) (wiredRecord, string, string) {
	t.Helper()
	record := newWiredRecord(t)
	id, root := swathtest.SeedInventoryInUse(t, record.Wired, paths...)
	return record, id, root
}
