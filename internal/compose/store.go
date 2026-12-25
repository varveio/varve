// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package compose

import (
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/listingrun"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

// Record is the store surface that storage.Service, explore.Service, and
// storage.Refresher read and write.
type Record interface {
	storage.Repository
	storage.RefreshRepository
}

// Store is the store surface required to compose a server backend with
// listing reads, listing runs, imports, drop-offs, receiving, and deletion.
// Store does not include Close; store lifetime belongs to the host.
type Store interface {
	Record
	storage.InventoryListStore
	storage.InventoryImportStore
	storage.InventoryReceiveStore
	storage.InventoryDeletionStore
	listingrun.Bindings
	dropoff.CommittedInventories
	server.Store
}
