// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"

	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// retainSettledListing applies retention for settled when it retains
// (storage.SettledInventory.Retains), inside the settling transaction and
// after its use: the registration of each folder deleted is that in the
// Filesystem that holds home, when one does. It returns what the lister
// wrote for each inventory deleted, which the caller removes after the
// commit, and nothing when settled retains nothing.
func retainSettledListing(ctx context.Context, queries *sqlcgen.Queries, home string, settled storage.SettledInventory) ([]storage.ListingFiles, error) {
	if !settled.Retains() {
		return nil, nil
	}
	storagePK, err := getStoragePK(ctx, queries, settled.StorageID)
	if err != nil {
		return nil, err
	}
	place, found, err := ownFolderPlace(ctx, queries, home)
	if err != nil {
		return nil, err
	}

	var holder *storage.OwnFolderPlace
	if found {
		holder = &place
	}
	return retainListings(ctx, queries, storagePK, holder, settled)
}

// retainListings applies retention for settled, a listing of the whole
// storage that completed: it deletes the storage's other managed listings
// of the whole storage that have ended, as deleteInventory deletes one,
// the registration of each folder in holder included when it is Varve's
// (deleteInventoryFolder), holder nil while no Filesystem holds the home.
// The storage's retention setting determines which of these listings
// stay. Imported inventories and listings of one prefix are kept. It
// returns what the lister wrote for each inventory deleted.
func retainListings(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, holder *storage.OwnFolderPlace, settled storage.SettledInventory) ([]storage.ListingFiles, error) {
	params := sqlcgen.DeleteRetiredInventoriesParams{StoragePk: storagePK, CompletedID: settled.ID[:]}
	if settled.Replaced != nil {
		params.KeptID = settled.Replaced[:]
	}
	rows, err := queries.DeleteRetiredInventories(ctx, params)
	if err != nil {
		return nil, classify(err)
	}

	var holderPK int64
	if holder != nil && len(rows) > 0 {
		if holderPK, err = getStoragePK(ctx, queries, holder.Filesystem); err != nil {
			return nil, err
		}
	}
	dropped := make([]storage.ListingFiles, 0, len(rows))
	for _, row := range rows {
		id, err := inventoryIDValue(row.ID)
		if err != nil {
			return nil, err
		}
		if holder != nil {
			folder := storage.InventoryFolderPath(*holder, settled.StorageID, id)
			if err := deleteInventoryFolder(ctx, queries, holderPK, folder, id); err != nil {
				return nil, err
			}
		}

		deleted := storage.InventoryRecord{ID: id, StorageID: settled.StorageID, Ownership: storage.InventoryManaged, Attempt: int64Pointer(row.Attempt)}
		listing, _ := storage.ListingFilesOf(deleted)
		dropped = append(dropped, listing)
	}
	return dropped, nil
}
