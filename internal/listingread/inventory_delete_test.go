// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// inventoryFiles is every entry but a folder under the home's inventories
// folder, relative to it.
func (record *listerRecord) inventoryFiles(t *testing.T) []string {
	t.Helper()
	return swathtest.FilesUnder(t, record.home.InventoriesDirectory())
}
