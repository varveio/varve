// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// RemoveStorage finds the storage ref names and removes it in one write
// transaction: it reads the storage, the place of Varve's own rows from
// home, the storage's paths and its inventories; judge decides from them
// or refuses, and a refusal deletes nothing. Then it deletes, in the
// Filesystem that holds the home, the registrations at or under the plan's
// own folder that Varve wrote its keys on, and the storage, whose root,
// paths, tags, attributes, inventories, inventory handle and Bucket
// binding go with it by their foreign keys. The storage's reference to its selected inventory is
// checked at the end of that one statement, when both rows are gone. It
// returns the plan's removal and what Varve's lister wrote for the
// storage's managed inventories, for the caller to remove after the
// commit.
func (store *Store) RemoveStorage(ctx context.Context, ref storage.StorageRef, home string, judge storage.StorageRemovalJudge) (storage.StorageRemoval, []storage.ListingFiles, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.StorageRemoval{}, nil, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	id, err := resolveStorageRef(ctx, queries, ref)
	if err != nil {
		return storage.StorageRemoval{}, nil, err
	}
	snapshot, storagePK, err := store.readRemovalSnapshot(ctx, queries, id, home)
	if err != nil {
		return storage.StorageRemoval{}, nil, err
	}

	plan, err := judge(snapshot)
	if err != nil {
		return storage.StorageRemoval{}, nil, err
	}

	if plan.OwnFolder != "" && snapshot.Place != nil {
		if err := deleteOwnFolder(ctx, queries, snapshot.Place.Filesystem, plan.OwnFolder); err != nil {
			return storage.StorageRemoval{}, nil, err
		}
	}
	deleted, err := queries.DeleteStorage(ctx, storagePK)
	if err != nil {
		return storage.StorageRemoval{}, nil, classify(err)
	}
	if deleted != 1 {
		return storage.StorageRemoval{}, nil, errors.New("remove storage: the storage is not in the record the transaction read")
	}

	if err := tx.Commit(); err != nil {
		return storage.StorageRemoval{}, nil, classify(err)
	}
	store.reclaimSpace(ctx)
	return plan.Removal, plan.Listings, nil
}

// readRemovalSnapshot reads what a removal of id is judged by, and the
// storage's key.
func (store *Store) readRemovalSnapshot(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, home string) (storage.RemovalSnapshot, int64, error) {
	resource, err := readResource(ctx, queries, id)
	if err != nil {
		return storage.RemovalSnapshot{}, 0, err
	}
	if err := store.addInventoryHandle(ctx, queries, &resource); err != nil {
		return storage.RemovalSnapshot{}, 0, err
	}

	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return storage.RemovalSnapshot{}, 0, err
	}
	snapshot := storage.RemovalSnapshot{Resource: resource}

	place, found, err := ownFolderPlace(ctx, queries, home)
	if err != nil {
		return storage.RemovalSnapshot{}, 0, err
	}
	if found {
		snapshot.Place = &place
	}

	snapshot.Paths, err = writtenPaths(ctx, queries, storagePK)
	if err != nil {
		return storage.RemovalSnapshot{}, 0, err
	}
	snapshot.Inventories, err = removedInventories(ctx, queries, storagePK)
	if err != nil {
		return storage.RemovalSnapshot{}, 0, err
	}

	return snapshot, storagePK, nil
}

// writtenPaths reads every manual registration of the storage but its
// root: an automatic one does not hold a removal back.
func writtenPaths(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) ([]storage.WrittenPath, error) {
	rows, err := queries.ListStoragePathsWritten(ctx, sqlcgen.ListStoragePathsWrittenParams{Reserved: storage.ReservedKeyPrefix, StoragePk: storagePK})
	if err != nil {
		return nil, classify(err)
	}

	paths := make([]storage.WrittenPath, 0, len(rows))
	for _, row := range rows {
		written := storage.WrittenPath{
			Path:         row.Path,
			VarveHome:    row.VarveHome != 0,
			ReservedKeys: row.ReservedKeys != 0,
			OtherKeys:    row.OtherKeys != 0,
		}
		if description, ok := nullableString(row.Description); ok {
			written.Description = &description
		}
		paths = append(paths, written)
	}
	return paths, nil
}

// removedInventories reads every inventory of the storage in the order it
// was recorded.
func removedInventories(ctx context.Context, queries *sqlcgen.Queries, storagePK int64) ([]storage.RemovedInventory, error) {
	rows, err := queries.ListStorageInventoriesToRemove(ctx, storagePK)
	if err != nil {
		return nil, classify(err)
	}

	inventories := make([]storage.RemovedInventory, 0, len(rows))
	for _, row := range rows {
		if len(row.InventoryID) != len(extid.Payload{}) {
			return nil, errors.New("database contains invalid inventory ID")
		}
		inventory := storage.RemovedInventory{
			Status:    storage.InventoryStatus(row.Status),
			Ownership: storage.InventoryOwnership(row.Ownership),
			Location:  row.Location.String,
		}
		if row.Attempt.Valid {
			inventory.Attempt = &row.Attempt.Int64
		}
		copy(inventory.ID[:], row.InventoryID)
		inventories = append(inventories, inventory)
	}
	return inventories, nil
}

// deleteOwnFolder deletes the registration of folder, a path of the
// Filesystem holder, and of every path under it that Varve registered,
// with what is written on them: each one that carries a key beginning
// storage.ReservedKeyPrefix. A person's registration there stays.
func deleteOwnFolder(ctx context.Context, queries *sqlcgen.Queries, holder extid.StorageID, folder string) error {
	holderPK, err := getStoragePK(ctx, queries, holder)
	if err != nil {
		return err
	}

	params := sqlcgen.DeleteReservedPathsAtOrUnderParams{
		StoragePk: holderPK,
		Path:      folder,
		Reserved:  storage.ReservedKeyPrefix,
	}
	return classify(queries.DeleteReservedPathsAtOrUnder(ctx, params))
}
