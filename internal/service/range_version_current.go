// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"

	"github.com/varveio/swath/refresh"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// currentKeeping is the record as the refresher writes it. Once a new
// version of a Filesystem's managed listing in a local folder has
// committed, it points swath's CURRENT in that folder at the version, so
// that swath's own commands read the version the record names. The record
// stays the authority: Varve's reads open the version it names, never
// CURRENT.
type currentKeeping struct {
	storage.RefreshRepository
	setCurrent func(context.Context, string, string, string) error
}

// PublishInventoryVersion publishes update (the embedded RefreshRepository's) and then moves
// the listing's CURRENT to it (moveCurrent). A pointer that does not move
// leaves the version published, and the refresh as it is: the pointer is
// then behind the record, never ahead of it. Any failure to move it is
// taken so, a missing .swath/lock as much as another writer's pointer:
// swath's own move can fail for reasons the record does not share.
func (store currentKeeping) PublishInventoryVersion(ctx context.Context, id extid.StorageID, update storage.InventoryVersionUpdate) (storage.PathRefreshResult, error) {
	result, err := store.RefreshRepository.PublishInventoryVersion(ctx, id, update)
	if err == nil {
		_ = store.moveCurrent(ctx, id, update)
	}
	return result, err
}

// moveCurrent points CURRENT in the folder of the inventory update made a
// version of at that version, while the record still names it there. The
// pointer is read before the record is, and swath replaces it only while
// it is still the one read: absent, the version before, or one another
// writer left, which Varve replaces in a folder of its own. A later
// version's move, which follows its commit, then fails this one, so the
// pointer never goes back. A pointer swath cannot read stays. The
// inventory's owner lock is held shared throughout, so that a removal of
// the inventory's files waits (swathlist.LockVersions); one that removed
// them leaves no lock to take. The error says why the pointer did not
// move; nil also when the inventory is not a Filesystem's managed local
// listing.
func (store currentKeeping) moveCurrent(ctx context.Context, id extid.StorageID, update storage.InventoryVersionUpdate) error {
	location, err := store.publishedFolder(ctx, id, update)
	if err != nil || location == "" {
		return err
	}
	versions, err := swathlist.LockVersions(context.WithoutCancel(ctx), location)
	if err != nil {
		return err
	}
	defer versions.Close()

	current, err := refresh.Current(ctx, location)
	if err != nil {
		return err
	}
	if still, err := store.publishedFolder(ctx, id, update); err != nil || still != location {
		return err
	}
	set := store.setCurrent
	if set == nil {
		set = refresh.SetCurrent
	}
	return set(ctx, location, update.ManifestSHA256, current)
}

// publishedFolder is the folder of the inventory in use of id while the
// record names update's version of it, a Filesystem's managed listing in a
// local folder; "" otherwise. A Bucket's listing may be in a local folder
// too, but CURRENT there is not Varve's to write.
func (store currentKeeping) publishedFolder(ctx context.Context, id extid.StorageID, update storage.InventoryVersionUpdate) (string, error) {
	handle, attached, err := store.GetInventoryHandle(ctx, id)
	if err != nil || id.Type != extid.Filesystem || !attached || !handle.Managed || listingread.RemoteLocation(handle.Location) ||
		handle.InventoryID == nil || *handle.InventoryID != update.Expected.InventoryID ||
		handle.ManifestSHA256 != update.ManifestSHA256 {
		return "", err
	}
	return handle.Location, nil
}
