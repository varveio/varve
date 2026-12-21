// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"path"
	"path/filepath"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

// OwnInventory is a completed Managed inventory as Varve's own rows need
// it: its ID and its stored location, "" for a requested inventory's run
// folder.
type OwnInventory struct {
	ID       extid.Payload
	Location string
}

// WriteResourceOwnFolders writes Varve's own rows in one transaction after
// an inventory event and at a server start: the home and db, and, for
// resource, inventories, its folder in the store and each of its inventory
// folders there, an adopted import's included. The transaction itself
// finds the Filesystem that holds the home and reads the resource's facts,
// its completed Managed inventories and the one it has in use, so a rename
// or a use committed before it is seen. It reports the place, and false
// when no Filesystem holds the home, having written nothing. It never
// refreshes.
func (s *Service) WriteResourceOwnFolders(ctx context.Context, home OwnHome, resource *extid.StorageID) (OwnFolderPlace, bool, error) {
	plan := func(snapshot OwnFolderSnapshot) []OwnFolderRow {
		folder := func(relative string) bool { return home.Folder(ctx, relative) }
		if !folder("") {
			return nil
		}
		rows := recordRows(folder, snapshot.Place)
		if resource != nil {
			rows = append(rows, resourceRows(home.Directory, folder, snapshot)...)
		}
		return rows
	}
	return s.repository.WriteResourceOwnFolders(ctx, home.Directory, resource, plan, Instant(s.now()))
}

// fixedRows are recordRows and inventories with what it holds while it is
// a real folder, for a write that registers a storage's own folder beneath
// it.
func fixedRows(folder func(string) bool, place OwnFolderPlace) []OwnFolderRow {
	rows := recordRows(folder, place)
	if folder(inventoriesFolder) {
		rows = append(rows, inventoriesRow(place))
	}
	return rows
}

// recordRows are the home, left alone at a Filesystem's root, and db with
// what it holds while it is a real folder. inventories is registered only
// with a storage's own folder beneath it, so a folder left there after the
// last of its inventories went gets no row.
func recordRows(folder func(string) bool, place OwnFolderPlace) []OwnFolderRow {
	rows := homeRow(place)
	if folder(databaseFolder) {
		rows = append(rows, OwnFolderRow{Path: path.Join(place.Home, databaseFolder), Tags: map[string]string{contentsTag: contentsDatabase}})
	}
	return rows
}

// resourceRows are inventories, the storage's own folder and one row per
// real folder of the store that holds one of its completed Managed
// inventories (heldFolders), with its keys; none while no such folder is
// there. A folder's row that is registered already is rewritten only while
// its direct varve.inventory_id names an inventory held there: otherwise a
// person registered another directory at that path.
func resourceRows(home string, real func(string) bool, snapshot OwnFolderSnapshot) []OwnFolderRow {
	own := snapshot.Storage
	var rows []OwnFolderRow
	for _, held := range heldFolders(home, own, snapshot.Inventories) {
		registered := path.Join(snapshot.Place.Home, inventoriesFolder, held.folder)
		if !storagepath.Valid(snapshot.Place.Filesystem, registered) || !real(path.Join(inventoriesFolder, held.folder)) {
			continue
		}
		rows = append(rows, OwnFolderRow{
			Path:            registered,
			Tags:            inUseTags(held.inUse),
			Attributes:      map[string]AttributeValue{inventoryIDAttribute: extid.NewInventoryID(held.named).String()},
			OnlyIfInventory: held.inventoryIDs(),
		})
	}
	if len(rows) == 0 || !real(path.Join(inventoriesFolder, own.ID.String())) {
		return nil
	}

	// inventories and the storage's own folder come first: a dataset
	// adopted at the storage's folder is one row that gets both sets of
	// keys.
	return append([]OwnFolderRow{inventoriesRow(snapshot.Place), storageFolderRow(snapshot.Place, own)}, rows...)
}

// heldFolder is a folder of the store, by its path below inventories, that
// holds one or more of a storage's completed Managed inventories, held:
// inUse while it holds the one the storage has in use, and named, the
// inventory its attribute names, that one then and otherwise its newest.
type heldFolder struct {
	folder string
	held   []extid.Payload
	named  extid.Payload
	inUse  bool
}

// inventoryIDs are the external IDs of the inventories the folder holds,
// one of which the direct varve.inventory_id of a row Varve rewrites there
// names (OwnFolderRow.OnlyIfInventory).
func (held heldFolder) inventoryIDs() []string {
	ids := make([]string, len(held.held))
	for index, inventory := range held.held {
		ids[index] = extid.NewInventoryID(inventory).String()
	}
	return ids
}

// heldFolders are the distinct folders of the store that hold own's
// completed Managed inventories, newest first: a requested inventory's run
// folder or an adopted dataset's place, compared by path components.
func heldFolders(home string, own OwnStorage, inventories []OwnInventory) []heldFolder {
	var folders []heldFolder
	index := map[string]int{}
	for _, inventory := range inventories {
		folder, ok := inventoryFolder(home, own.ID, inventory)
		if !ok {
			continue
		}
		at, seen := index[folder]
		if !seen {
			at = len(folders)
			index[folder] = at
			folders = append(folders, heldFolder{folder: folder, named: inventory.ID})
		}
		folders[at].held = append(folders[at].held, inventory.ID)

		if own.InUse != nil && *own.InUse == inventory.ID {
			folders[at].inUse = true
			folders[at].named = inventory.ID
		}
	}
	return folders
}

// inventoryFolder is the inventory's folder in the store: a requested
// inventory's run folder, or an adopted dataset's place.
func inventoryFolder(home string, resource extid.StorageID, inventory OwnInventory) (string, bool) {
	if inventory.Location == "" {
		return resource.String() + "/" + extid.NewInventoryID(inventory.ID).String(), true
	}
	return storeFolder(home, resource, inventory.Location)
}

// storeFolder is location's place in the store, STORAGE-ID or a folder
// below it, compared by path components, and whether location is there.
func storeFolder(home string, resource extid.StorageID, location string) (string, bool) {
	relative, err := filepath.Rel(filepath.Join(home, inventoriesFolder), location)
	if err != nil || filepath.IsAbs(relative) {
		return "", false
	}

	if first, _, _ := strings.Cut(relative, string(filepath.Separator)); first == ".." {
		return "", false
	}

	relative = filepath.ToSlash(relative)
	if first, _, _ := strings.Cut(relative, "/"); first != resource.String() {
		return "", false
	}
	return relative, true
}

// StorageIDs returns the ID of every Filesystem and Bucket in the record.
func (s *Service) StorageIDs(ctx context.Context) ([]extid.StorageID, error) {
	filesystems, err := s.repository.ListFilesystems(ctx)
	if err != nil {
		return nil, err
	}
	buckets, err := s.repository.ListBuckets(ctx)
	if err != nil {
		return nil, err
	}

	ids := make([]extid.StorageID, 0, len(filesystems)+len(buckets))
	for _, record := range filesystems {
		ids = append(ids, filesystemStorageID(record.ID))
	}
	for _, record := range buckets {
		ids = append(ids, extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}})
	}
	return ids, nil
}
