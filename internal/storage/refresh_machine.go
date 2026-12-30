// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"

	"github.com/varveio/varve/internal/extid"
)

// FilesystemRefresh is the outcome of asking for a new listing of one
// Filesystem. On success it holds the inventory and whether it was started.
type FilesystemRefresh struct {
	StorageID extid.StorageID
	Slug      *string
	Inventory InventoryRecord
	Created   bool
	Err       error
}

// RefreshMachine asks for a listing of each Filesystem of the specified
// machine in the repository's order: those without a slug first, by ID,
// then by slug. Create checks that each disk belongs to this machine
// before asking the lister to read it.
func (lister *InventoryLister) RefreshMachine(ctx context.Context, machineID extid.Payload) ([]FilesystemRefresh, error) {
	filesystems, err := lister.store.ListFilesystems(ctx)
	if err != nil {
		return nil, err
	}

	var results []FilesystemRefresh
	for _, filesystem := range filesystems {
		if filesystem.IsRemote() || filesystem.Machine.ID != machineID {
			continue
		}
		id := filesystemStorageID(filesystem.ID)
		inventory, created, err := lister.Create(ctx, id, InventoryCreateRequest{})
		results = append(results, FilesystemRefresh{StorageID: id, Slug: filesystem.Slug, Inventory: inventory, Created: created, Err: err})
	}
	return results, nil
}
