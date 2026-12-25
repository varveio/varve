// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// StorageRemoval is what removing a storage took out of the record and
// what it left where it was: the storage as it was just before, the
// registered paths that count, its inventories, the locations of the
// external ones in the order they were recorded, and the path of a
// Filesystem's marker, nil when it required none. CleanupError is why
// what Varve's lister wrote for the storage was not all removed after the
// commit, nil when it was; the storage is removed either way.
type StorageRemoval struct {
	Resource                   Resource
	PathCount                  int64
	InventoryCount             int64
	ExternalInventoryLocations []string
	MarkerPath                 *string
	CleanupError               error
}

// RemovalSnapshot is what a removal's transaction reads before it deletes
// anything: the storage, the place of Varve's own rows, nil when no
// Filesystem holds the home, every manual registration of the storage but
// its root, and every inventory of the storage in the order it was
// recorded.
type RemovalSnapshot struct {
	Resource    Resource
	Place       *OwnFolderPlace
	Paths       []WrittenPath
	Inventories []RemovedInventory
}

// WrittenPath is a registered path as a removal counts it: its
// description; VarveHome, whether it is the home's row as Varve registered
// it, a mark in the record that only the transaction inserting that row
// sets; whether it carries a tag or attribute whose key begins
// ReservedKeyPrefix, which only Varve writes; and whether it carries one
// whose key does not.
type WrittenPath struct {
	Path         string
	Description  *string
	VarveHome    bool
	ReservedKeys bool
	OtherKeys    bool
}

// RemovedInventory is an inventory as a removal reads it, with its
// attempt, nil when it has none.
type RemovedInventory struct {
	ID        extid.Payload
	Status    InventoryStatus
	Ownership InventoryOwnership
	Location  string
	Attempt   *int64
}

// RemovalPlan is what a removal deletes besides the storage and every row
// that hangs on it: OwnFolder, the storage's own folder in the Filesystem
// that holds the home, whose registration goes with that of each folder
// under it that Varve registered; "" when no Filesystem holds the home.
// Listings is what Varve's lister wrote for the storage's managed
// inventories, removed after the commit.
type RemovalPlan struct {
	Removal   StorageRemoval
	OwnFolder string
	Listings  []ListingFiles
}

// StorageRemovalJudge decides a removal from what its transaction read,
// or refuses it. It runs inside that transaction, must not call the
// repository, may run more than once on transaction retry, and must be safe
// to rerun.
type StorageRemovalJudge func(RemovalSnapshot) (RemovalPlan, error)

// StorageRemovalRepository removes a storage from the record.
type StorageRemovalRepository interface {
	// RemoveStorage finds the storage ref names, the place of Varve's own
	// rows from home, and what judge needs, in one write transaction; a
	// refusal of judge deletes nothing. Otherwise it deletes, in the
	// Filesystem that holds the home, the registrations at or under the
	// plan's own folder that carry a key beginning ReservedKeyPrefix, and
	// the storage with its root, its paths and their metadata and
	// observations, its inventories and its inventory handle, in that
	// transaction. It returns the plan's removal and its listings.
	RemoveStorage(ctx context.Context, ref StorageRef, home string, judge StorageRemovalJudge) (StorageRemoval, []ListingFiles, error)
}

// RemoveStorage removes the Filesystem or Bucket ref names from the record
// in one transaction, as deleteStorage says: a storage that has an active
// inventory is refused, with force and without it, and one with a path
// that counts or an inventory is refused unless force is true. home is the
// record's home, "" when unknown. After the commit it removes what Varve's
// lister wrote for the storage's managed inventories, and the storage's
// own folder of inventories when that leaves it empty; a failure there is
// the removal's CleanupError. It writes nothing else to any disk; a
// Filesystem's marker stays where it is.
func (s *Service) RemoveStorage(ctx context.Context, ref StorageRef, home string, force bool) (StorageRemoval, error) {
	removal, listings, err := s.repository.RemoveStorage(ctx, ref, home, func(snapshot RemovalSnapshot) (RemovalPlan, error) {
		return judgeRemoval(snapshot, force)
	})
	if err != nil {
		return StorageRemoval{}, err
	}

	removal.CleanupError = s.removeStorageListingFiles(context.WithoutCancel(ctx), removal.Resource.ID(), listings)
	return removal, nil
}

// removeStorageListingFiles removes the listings of the removed storage
// storageID, and then its own folder of inventories when it is empty.
func (s *Service) removeStorageListingFiles(ctx context.Context, storageID extid.StorageID, listings []ListingFiles) error {
	if s.listingFiles == nil {
		return nil
	}

	var err error
	if len(listings) > 0 {
		err = s.listingFiles.RemoveListings(ctx, listings)
	}
	return errors.Join(err, s.listingFiles.RemoveStorageFolder(ctx, storageID))
}

// judgeRemoval refuses a storage being listed, then one that is not empty
// without force, and otherwise answers what goes.
func judgeRemoval(snapshot RemovalSnapshot, force bool) (RemovalPlan, error) {
	id := snapshot.Resource.ID()
	for _, inventory := range snapshot.Inventories {
		if inventory.Status.Active() {
			return RemovalPlan{}, inventoryActive(snapshot.Resource, inventory)
		}
	}

	removal := StorageRemoval{
		Resource:                   snapshot.Resource,
		PathCount:                  countedPaths(snapshot),
		InventoryCount:             int64(len(snapshot.Inventories)),
		ExternalInventoryLocations: []string{},
	}
	if !force && (removal.PathCount > 0 || removal.InventoryCount > 0) {
		return RemovalPlan{}, storageNotEmpty(removal)
	}

	for _, inventory := range snapshot.Inventories {
		if inventory.Ownership == InventoryExternal {
			removal.ExternalInventoryLocations = append(removal.ExternalInventoryLocations, inventory.Location)
		}
	}
	if filesystem := snapshot.Resource.Filesystem; filesystem != nil && filesystem.MarkerExpected {
		marker := markerPath(recordedPath(*filesystem))
		removal.MarkerPath = &marker
	}

	plan := RemovalPlan{Removal: removal}
	for _, inventory := range snapshot.Inventories {
		if listing, managed := listingFilesOf(id, inventory.ID, inventory.Ownership, inventory.Attempt); managed {
			plan.Listings = append(plan.Listings, listing)
		}
	}
	if snapshot.Place != nil {
		plan.OwnFolder = path.Join(snapshot.Place.Home, inventoriesFolder, id.String())
	}
	return plan, nil
}

// countedPaths is the number of the storage's paths that keep it from
// being removed: those of the snapshot, which leaves out the root and the
// automatic registrations, but those that are Varve's alone.
func countedPaths(snapshot RemovalSnapshot) int64 {
	var home *string
	if place := snapshot.Place; place != nil && place.Filesystem == snapshot.Resource.ID() {
		home = &place.Home
	}

	var count int64
	for _, written := range snapshot.Paths {
		if home == nil || !varveAlone(*home, written) {
			count++
		}
	}
	return count
}

// varveAlone reports whether written, a path of the Filesystem that holds
// the home at home, is one of the folders Varve registers, Varve
// registered it, and it carries nothing but what Varve writes. VarveHome
// shows that Varve registered the home, and Varve's keys that it
// registered another of its folders; a request may write neither, while it
// may copy the home's description, so a row of the same shape without
// them is a person's. What Varve writes is no description but the home's
// own, and no key that does not begin ReservedKeyPrefix.
func varveAlone(home string, written WrittenPath) bool {
	relative, own := ownFolderOf(home, written.Path)
	if !own || written.OtherKeys {
		return false
	}

	if relative == "" {
		return written.VarveHome && (written.Description == nil || *written.Description == homeDescription)
	}
	return written.ReservedKeys && written.Description == nil
}

// ownFolderOf reports whether p is one of the folders Varve registers in
// the Filesystem that holds the home at home: the home, db, inventories, a
// storage's own folder inventories/{storage ID}, or an inventory folder
// inventories/{storage ID}/{inventory ID}. It answers p relative to the
// home, "" for the home.
func ownFolderOf(home, p string) (string, bool) {
	relative := p
	if home != "" {
		if p == home {
			return "", true
		}
		var below bool
		relative, below = strings.CutPrefix(p, home+"/")
		if !below {
			return "", false
		}
	}

	parts := strings.Split(relative, "/")
	switch {
	case relative == databaseFolder || relative == inventoriesFolder:
		return relative, true
	case parts[0] != inventoriesFolder || len(parts) > 3:
		return relative, false
	}
	if _, err := extid.ParseStorageID(parts[1]); err != nil {
		return relative, false
	}
	if len(parts) == 3 {
		if _, err := extid.ParseAs(parts[2], extid.Inventory); err != nil {
			return relative, false
		}
	}
	return relative, true
}

// storageNotEmpty refuses a removal without force, counting what it would
// remove.
func storageNotEmpty(removal StorageRemoval) error {
	message := fmt.Sprintf("%s has %d registered paths and %d inventories; remove it with force", storageName(removal.Resource), removal.PathCount, removal.InventoryCount)
	return apierr.New(apierr.CodeStorageNotEmpty, message, map[string]any{
		"storage_id":      removal.Resource.ID().String(),
		"path_count":      removal.PathCount,
		"inventory_count": removal.InventoryCount,
	})
}

// inventoryActive refuses a removal while inventory is listing the
// storage.
func inventoryActive(resource Resource, inventory RemovedInventory) error {
	id := extid.NewInventoryID(inventory.ID).String()
	message := fmt.Sprintf("%s is being listed by %s, which is %s; cancel it first", storageName(resource), id, inventory.Status)
	return apierr.New(apierr.CodeInventoryActive, message, map[string]any{
		"storage_id":   resource.ID().String(),
		"inventory_id": id,
	})
}

// storageName is how a message names a storage: its slug, or its ID when
// it has none.
func storageName(resource Resource) string {
	if slug, ok := resource.Slug(); ok {
		return slug
	}

	return resource.ID().String()
}
