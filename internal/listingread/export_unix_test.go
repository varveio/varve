// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingread

import "github.com/varveio/varve/internal/swathsource"

// InventoryRowsWithBoundaryForTest exposes inventoryRowsWithBoundary for
// external composition tests.
func InventoryRowsWithBoundaryForTest() swathsource.Lister {
	return inventoryRowsWithBoundary()
}
