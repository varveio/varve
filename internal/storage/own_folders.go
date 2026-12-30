// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"path"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

// The direct metadata Varve writes on its own folders (updateStorage and
// "Varve's folders for inventories" in api/v1/openapi.yaml): db and
// inventories say what they hold, a storage's own folder what is true of the
// storage, which every inventory folder beneath it inherits, and an
// inventory folder its inventory's state.
const (
	// homeDescription is the description of the home's row, written only by
	// the write that registers it.
	homeDescription = "Varve's record: its database and its inventories."

	// contentsTag says what db and inventories hold.
	contentsTag         = "varve.contents"
	contentsDatabase    = "database"
	contentsInventories = "inventories"

	// folderInUseTag says whether the storage has the folder's inventory in
	// use, and folderStatusTag is that inventory's status.
	folderInUseTag  = "varve.in_use"
	folderStatusTag = "varve.inventory_status"

	// inventoryIDAttribute is the inv_ ID of the folder's inventory.
	inventoryIDAttribute = "varve.inventory_id"

	// The tags of a storage's own folder. The record rewrites storageSlugTag
	// on a rename of the storage, and machineSlugTag on one of the machine,
	// in the rename's transaction; its queries spell the keys as these do.
	storageIDTag       = "varve.storage_id"
	storageSlugTag     = "varve.storage_slug"
	storageKindTag     = "varve.storage_kind"
	storageProtocolTag = "varve.protocol"
	machineSlugTag     = "varve.machine_slug"

	databaseFolder    = "db"
	inventoriesFolder = "inventories"
)

// OwnHome is Varve's home as its own rows are written from it: Directory,
// its absolute path, which had no symlink component when the record
// opened, and Folder, which reports, from the disk, whether the folder at
// a relative path below the home, "" for the home, opens as a directory
// from the filesystem root without following a symlink. Folder runs inside
// the write's transaction; a nil Folder registers nothing.
type OwnHome struct {
	Directory string
	Folder    func(ctx context.Context, relative string) bool
}

// OwnFolderPlace is where Varve's own rows go: the Filesystem of the
// record's own machine that holds the home, and the home's path in it, ""
// at its root.
type OwnFolderPlace struct {
	Filesystem extid.StorageID
	Home       string
}

// OwnFolderSnapshot is what a write of Varve's own rows for a resource
// read in its transaction (WriteResourceOwnFolders): the place, and for a
// resource what its own folder says of it and its completed Managed
// inventories, newest first.
type OwnFolderSnapshot struct {
	Place       OwnFolderPlace
	Storage     OwnStorage
	Inventories []OwnInventory
}

// OwnFolderRow is one of Varve's own rows: its path in the Filesystem that
// holds the home, its direct tags and attributes, and a description written
// only when this write registers the path. OnlyIfRegistered writes the
// keys only on a row that is registered already. OnlyIfInventory, when not
// empty, writes them on a row that is registered already only when its
// direct varve.inventory_id is one of these inventory IDs (Admits), read in
// the writing transaction.
type OwnFolderRow struct {
	Path             string
	Tags             map[string]string
	Attributes       map[string]AttributeValue
	Description      *string
	OnlyIfRegistered bool
	OnlyIfInventory  []string
}

// Admits reports whether the row may be written over a registered row
// whose direct attributes are attributes: always without OnlyIfInventory,
// and otherwise only when its varve.inventory_id names one of those
// inventories.
func (row OwnFolderRow) Admits(attributes map[string]AttributeValue) bool {
	if len(row.OnlyIfInventory) == 0 {
		return true
	}
	named, ok := attributes[inventoryIDAttribute].(string)
	return ok && slices.Contains(row.OnlyIfInventory, named)
}

// OwnFolderPlan returns the rows to write from what the transaction read.
type OwnFolderPlan func(OwnFolderSnapshot) []OwnFolderRow

// OwnStorage is a storage as its own folder in Varve's record describes
// it, read in the transaction that writes the folder: Slug, "" for a
// Filesystem with none; a Bucket's Provider; a Filesystem's MachineSlug;
// and the inventory the storage has in use, nil for none.
type OwnStorage struct {
	ID             extid.StorageID
	Slug           string
	Provider       BucketProvider
	RemoteProtocol string
	MachineSlug    string
	InUse          *extid.Payload
}

// OwnInventoryFolder is a managed inventory that has ended, whose folder
// Varve registers.
type OwnInventoryFolder struct {
	ID     extid.Payload
	Status InventoryStatus
}

// OwnStorageFolders is a storage and those of its managed inventories that
// have ended.
type OwnStorageFolders struct {
	Storage     OwnStorage
	Inventories []OwnInventoryFolder
}

// ListingUse is what the settling transaction's step 2 did with a listing
// of the whole storage that completed (createInventory, One transaction
// settles it).
type ListingUse uint8

const (
	// ListingUseNotTried is every other ending: nothing was put in use.
	ListingUseNotTried ListingUse = iota
	// ListingUsed put the listing in use.
	ListingUsed
	// ListingUseRefused refused to put it in use and recorded use_error.
	ListingUseRefused
)

// SettledInventory is a managed inventory as the transaction that settles
// it hands it to retention, after its status, result and use are
// written. Replaced is the inventory step 2 took out of use, nil for none.
type SettledInventory struct {
	ID        extid.Payload
	StorageID extid.StorageID
	Status    InventoryStatus
	Use       ListingUse
	Replaced  *extid.Payload

	// Received reports a listing a client made (OriginClient), whose retention
	// deletes only others of that origin.
	Received bool
}

// Retains reports whether settling the inventory applies retention: a
// listing of the whole storage that completed and was put in use. A
// refused use, a listing of one prefix, and every other status, drop
// nothing.
func (settled SettledInventory) Retains() bool {
	return settled.Status == InventoryCompleted && settled.Use == ListingUsed
}

// SettledFolders is what the settling transaction leaves to do after it
// commits: the first observation of each registration it made in Holder,
// the Filesystem that holds the home (zero when none does), and the files
// of each inventory retention deleted. Nothing of either is done before
// the commit.
type SettledFolders struct {
	Holder     extid.StorageID
	Registered []SettledRegistration
	Dropped    []ListingFiles
}

// SettledRegistration is a path the settling transaction registered and
// the key of that registration, which its first observation must still
// find.
type SettledRegistration struct {
	Path string
	Key  RegistrationKey
}

// InventoryFolder is the absolute folder of a managed inventory under the
// home: inventories, the storage's ID and the inventory's ID.
func InventoryFolder(home string, storageID extid.StorageID, id extid.Payload) string {
	return filepath.Join(home, ManagedListingLocation(storageID, id))
}

// ManagedListingLocation is InventoryFolder relative to the home: the
// location the record holds for a managed listing in use, so that a home
// moved or restored to another folder reads its own listing.
func ManagedListingLocation(storageID extid.StorageID, id extid.Payload) string {
	return filepath.Join(inventoriesFolder, storageID.String(), extid.NewInventoryID(id).String())
}

// OwnFolderRows are the rows due when a Filesystem that holds the home is
// added: the home and db, and while any storage has an ended managed
// inventory, inventories, each such storage's own folder and the folder of
// each such inventory. Which folders are due follows from the record
// alone; each due folder that is there then gets its row, whether or not
// the folders beneath it are.
func OwnFolderRows(ctx context.Context, home OwnHome, place OwnFolderPlace, storages []OwnStorageFolders) []OwnFolderRow {
	if home.Folder == nil || !home.Folder(ctx, "") {
		return nil
	}
	rows := homeRow(place)
	if home.Folder(ctx, databaseFolder) {
		rows = append(rows, OwnFolderRow{Path: path.Join(place.Home, databaseFolder), Tags: map[string]string{contentsTag: contentsDatabase}})
	}
	if len(storages) == 0 || !home.Folder(ctx, inventoriesFolder) {
		return rows
	}

	rows = append(rows, inventoriesRow(place))
	for _, folders := range storages {
		if home.Folder(ctx, path.Join(inventoriesFolder, folders.Storage.ID.String())) {
			rows = append(rows, storageFolderRow(place, folders.Storage))
		}
		for _, inventory := range folders.Inventories {
			row := inventoryFolderRow(place, folders.Storage, inventory)
			relative := path.Join(inventoriesFolder, folders.Storage.ID.String(), extid.NewInventoryID(inventory.ID).String())
			if storagepath.Valid(place.Filesystem, row.Path) && home.Folder(ctx, relative) {
				rows = append(rows, row)
			}
		}
	}
	return rows
}

// homeRow is the home's row with its description, none for a home at a
// Filesystem's root, which is left alone.
func homeRow(place OwnFolderPlace) []OwnFolderRow {
	if place.Home == "" {
		return nil
	}
	description := homeDescription
	return []OwnFolderRow{{Path: place.Home, Description: &description}}
}

func inventoriesRow(place OwnFolderPlace) OwnFolderRow {
	return OwnFolderRow{Path: path.Join(place.Home, inventoriesFolder), Tags: map[string]string{contentsTag: contentsInventories}}
}

// storageFolderRow is a storage's own folder with its tags: its ID, slug
// and kind, and a Bucket's provider or a Filesystem's machine's slug.
func storageFolderRow(place OwnFolderPlace, own OwnStorage) OwnFolderRow {
	tags := map[string]string{storageIDTag: own.ID.String()}
	if own.Slug != "" {
		tags[storageSlugTag] = own.Slug
	}
	if own.ID.Type == extid.Bucket {
		tags[storageKindTag] = "bucket"
		tags[storageProtocolTag] = ProviderName(own.Provider)
	} else {
		tags[storageKindTag] = "filesystem"
		if own.RemoteProtocol != "" {
			tags[storageProtocolTag] = own.RemoteProtocol
		}
		if own.MachineSlug != "" {
			tags[machineSlugTag] = own.MachineSlug
		}
	}
	return OwnFolderRow{Path: path.Join(place.Home, inventoriesFolder, own.ID.String()), Tags: tags}
}

// inventoryFolderRow is an inventory's folder with its keys: in use while
// the storage has it in use, its status, and its ID. It creates a missing
// row but writes a registered one only when that row is already Varve's
// for this inventory, so a row a person registered there first is never
// claimed, and deletion and retention, which remove only Varve's row,
// leave it.
func inventoryFolderRow(place OwnFolderPlace, own OwnStorage, inventory OwnInventoryFolder) OwnFolderRow {
	tags := inUseTags(own.InUse != nil && *own.InUse == inventory.ID)
	tags[folderStatusTag] = string(inventory.Status)
	named := extid.NewInventoryID(inventory.ID).String()
	return OwnFolderRow{
		Path:            InventoryFolderPath(place, own.ID, inventory.ID),
		Tags:            tags,
		Attributes:      map[string]AttributeValue{inventoryIDAttribute: named},
		OnlyIfInventory: []string{named},
	}
}

// inUseTags is varve.in_use as every writer of an inventory folder spells
// it: true on the folder that holds the inventory its storage has in use.
func inUseTags(inUse bool) map[string]string {
	return map[string]string{folderInUseTag: strconv.FormatBool(inUse)}
}

// WriteOwnFolders registers the rows due when added, a Filesystem just
// added or moved here, holds the home (OwnFolderRows), in one transaction
// that finds the place and reads the record. It reports false, having
// written nothing, when added does not hold the home. It never refreshes.
func (s *Service) WriteOwnFolders(ctx context.Context, home OwnHome, added extid.StorageID) (bool, error) {
	return s.repository.WriteOwnFolders(ctx, home, added, Instant(s.now()))
}
