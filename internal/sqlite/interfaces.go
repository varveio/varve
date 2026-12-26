// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import "github.com/varveio/varve/internal/storage"

// Compile-time assertions that *Store implements every storage persistence
// contract defined by internal/storage.
var (
	_ storage.Repository             = (*Store)(nil)
	_ storage.RefreshRepository      = (*Store)(nil)
	_ storage.InventoryListStore     = (*Store)(nil)
	_ storage.InventoryImportStore   = (*Store)(nil)
	_ storage.InventoryReceiveStore  = (*Store)(nil)
	_ storage.InventoryDeletionStore = (*Store)(nil)
)
