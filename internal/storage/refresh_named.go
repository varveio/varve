// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"maps"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// NamedListing is the inventory a refresh names
// (api/v1/spec/api/refreshPath-named-listing.md#a-listing-named), as the record
// holds it once a listing that stopped was settled, with the place of its files.
type NamedListing struct {
	Inventory UsableInventory
	Location  string
}

// NamedListingResolver opens the listing of an inventory a refresh names
// for a Filesystem, in place of the one in use: a listing of the whole
// storage or of one prefix, which must be the listing handle records (its
// manifest's SHA-256). It reads the listing's files alone and no disk.
type NamedListingResolver interface {
	ResolveNamedListing(ctx context.Context, id extid.StorageID, binding RefreshBinding, handle InventoryHandleRecord) (observation.MultiSource, error)
}

// NamedListingFence is the inventory a named refresh read and the manifest
// it read, which its write transaction checks again: the observations are
// written only while the record still holds that inventory, completed,
// of this storage, listing the path named, with that manifest.
type NamedListingFence struct {
	InventoryID    extid.Payload
	ManifestSHA256 string
}

// namedPublisher writes a named refresh behind its fence.
type namedPublisher interface {
	PublishNamedRefresh(ctx context.Context, id extid.StorageID, fence NamedListingFence, read PathRead) (PathRefreshResult, error)
}

// CheckNamedMembers refuses the members a request that names its listing
// may not have, for the storage id: the four mistakes of api/v1/spec/api/refreshPath-named-listing.md#a-listing-named
// in their order, inventory_id on a Bucket's path, inventory_id beside
// source live, and expected_inventory_id beside it; then inventory_id
// for an unregistered target and finally any other refused member. The
// root is refused before this.
func CheckNamedMembers(id extid.StorageID, request PathRefreshRequest, unregistered bool) error {
	switch {
	case id.Type == extid.Bucket:
		return refusedMember("inventory_id", "a path of a Bucket is never refreshed from a listing named")
	case request.Source != nil && *request.Source == EntrySourceLive:
		return refusedMember("inventory_id", "a live read reads no listing")
	case request.ExpectedInventoryID != nil:
		return refusedMember("expected_inventory_id", "a request that names its listing expects none in use")
	}
	if unregistered {
		return refusedMember("inventory_id", "an unregistered folder is read into the inventory in use")
	}
	return checkRefreshMembers(pathStorage{id: id}, EntrySourceInventory, request)
}

// CheckNamed refuses reading path of the storage id from inventory, by the
// checks of api/v1/spec/api/refreshPath-named-listing.md#a-listing-named after the inventory is found, in their
// order: of this storage, completed, and listing the path. The caller
// reads inventory after settling a listing that stopped.
func CheckNamed(id extid.StorageID, path string, inventory InventoryRecord) error {
	switch {
	case inventory.StorageID != id:
		return namedNotUsable(id, inventory.ID, UseRefusedOtherStorage, nil)
	case inventory.Status != InventoryCompleted || inventory.Result == nil:
		return namedNotUsable(id, inventory.ID, UseRefusedNotCompleted, nil)
	case inventory.ScopePrefix != nil && !atOrUnder(*inventory.ScopePrefix, path):
		return namedNotUsable(id, inventory.ID, "outside_prefix", map[string]any{"scope_prefix": *inventory.ScopePrefix, "path": path})
	}
	return nil
}

// CheckNamedFence is CheckNamed of inventory as a named refresh's write
// transaction reads it, and then refuses, as a listing that can no longer
// be opened as it was read (unreadable), an inventory whose recorded
// manifest is not the one fence read.
func CheckNamedFence(id extid.StorageID, path string, fence NamedListingFence, inventory InventoryRecord) error {
	if err := CheckNamed(id, path, inventory); err != nil {
		return err
	}
	if inventory.ID != fence.InventoryID || inventory.Result.ManifestSHA256 != fence.ManifestSHA256 {
		return namedNotUsable(id, fence.InventoryID, UseRefusedUnreadable, nil)
	}
	return nil
}

// atOrUnder reports whether path is scope or a path scope is above,
// component by component.
func atOrUnder(scope, path string) bool {
	return path == scope || strings.HasPrefix(path, scope+"/")
}

// namedNotUsable is INVENTORY_NOT_USABLE for a refresh from the inventory
// named, with reason and any further details.
func namedNotUsable(id extid.StorageID, inventory extid.Payload, reason string, more map[string]any) error {
	details := map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(inventory).String(),
		"reason":       reason,
	}
	maps.Copy(details, more)
	return apierr.New(codeInventoryNotUsable, "the inventory named cannot serve this refresh", details)
}

// RefreshNamed reads path, a registered path of a Filesystem that is not
// the root, and the registered paths under it, from the listing named,
// and publishes by refreshPath's rules (PathRead.Settle,
// api/v1/spec/api/refreshPath-publication.md#what-a-read-publishes) behind the
// listing's fence. The caller has made every check before the read
// (CheckNamedMembers, CheckNamed). The read began and ended when the
// listing did, and left something out when its result is truncated;
// nothing outside a prefix listing's folder is something it left out,
// and the folder at its prefix is a directory holding the result's
// figures. A listing that cannot be opened as recorded is
// INVENTORY_NOT_USABLE with the reason unreadable; a read that fails or
// is canceled publishes nothing.
func (service *Refresher) RefreshNamed(ctx context.Context, id extid.StorageID, path string, named NamedListing, requireFull bool) (PathRefreshResult, error) {
	record := named.Inventory.Record
	publisher, ok := service.repository.(namedPublisher)
	if !ok || record.Result == nil {
		return PathRefreshResult{}, errors.New("refresh: a named listing cannot be published here")
	}

	handle := namedHandle(named)
	fence := NamedListingFence{InventoryID: record.ID, ManifestSHA256: handle.ManifestSHA256}
	for attempt := 1; ; attempt++ {
		read, err := service.readNamed(ctx, id, path, named, handle)
		if err != nil {
			return PathRefreshResult{}, err
		}
		read.RequireFull = requireFull

		result, err := publisher.PublishNamedRefresh(ctx, id, fence, read)
		if errors.Is(err, errPathRegisteredDuringRead) && attempt < maxReadAttempts {
			continue
		}
		if errors.Is(err, errPathRegisteredDuringRead) {
			read.KeepUncaptured = true
			result, err = publisher.PublishNamedRefresh(ctx, id, fence, read)
		}
		if err != nil {
			return PathRefreshResult{}, err
		}
		result.Source = EntrySourceInventory
		return result, nil
	}
}

// namedHandle is the handle the listing named is opened by, as the record
// holds it: its place, its manifest's SHA-256, whether it is managed and,
// for a listing in objects, its pins.
func namedHandle(named NamedListing) InventoryHandleRecord {
	record := named.Inventory.Record
	inventoryID := record.ID
	return InventoryHandleRecord{
		InventoryID:       &inventoryID,
		ScopePrefix:       inventoryScopePrefix(record),
		Location:          named.Location,
		PublishedAt:       record.Result.ListingFinishedAt.UTC(),
		ManifestSHA256:    record.Result.ManifestSHA256,
		VolumeID:          record.Result.VolumeID,
		UnreadEntriesOnly: record.Result.UnreadEntriesOnly,
		Snapshot:          append([]byte(nil), named.Inventory.Snapshot...),
		Managed:           record.Ownership == InventoryManaged,
	}
}

// readNamed is one read of path and the registered paths under it, as
// registered now, from the listing handle names.
func (service *Refresher) readNamed(ctx context.Context, id extid.StorageID, path string, named NamedListing, handle InventoryHandleRecord) (PathRead, error) {
	record := named.Inventory.Record
	result := record.Result
	if result.ListingStartedAt == nil {
		return PathRead{}, namedNotUsable(id, record.ID, UseRefusedUnreadable, nil)
	}
	resolver, ok := service.resolver.(NamedListingResolver)
	if !ok {
		return PathRead{}, apierr.New(apierr.CodeCapabilityUnavailable, "a refresh from a listing named is unavailable", nil)
	}
	binding, err := service.repository.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return PathRead{}, err
	}

	observer, err := resolver.ResolveNamedListing(ctx, id, binding, handle)
	if err != nil {
		return PathRead{}, namedUnreadable(ctx, id, record.ID, err)
	}
	defer closeObserver(observer)

	inventoryID := record.ID
	read := PathRead{
		StorageID:   id,
		Path:        path,
		Source:      ObservationSourceInventory,
		InventoryID: &inventoryID,
		Run:         handle.ManifestSHA256,
		BeganAt:     result.ListingStartedAt.UTC(),
		EndedAt:     result.ListingFinishedAt.UTC(),
		LeftOut:     result.Coverage != InventoryCoverageFull,
	}
	results, err := service.observe(ctx, &read, observer, observation.Limits{}, readUnder)
	if errors.Is(err, ErrPathRecordNotFound) {
		return PathRead{}, err
	}
	if err != nil {
		return PathRead{}, namedUnreadable(ctx, id, record.ID, err)
	}
	read.captureResults(results)
	applyInventoryCoverage(read, record.Ownership)
	if scope := record.ScopePrefix; scope != nil && read.Captured[*scope] {
		read.Found[*scope] = scopeFolder(*result, read.Found[*scope])
	}
	return read, nil
}

// leftOut truncates everything a listing that left something out found:
// what it did not hold may lie under any path, as with a filter its maker
// applied, which says what it left out but not where.
func leftOut(found map[string]ObservationRecord) {
	for path, record := range found {
		record.Coverage = observation.CoverageTruncated
		found[path] = record
	}
}

// scopeFolder is what a listing of one prefix found at the folder of its
// prefix: a directory whose subtree holds the figures of the listing's
// result, truncated when the listing left something out. The entry's own
// facts and the subtree's last change are the ones the read found there,
// if it found the folder.
func scopeFolder(result InventoryResult, found ObservationRecord) ObservationRecord {
	folder := ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull}
	if result.Coverage != InventoryCoverageFull {
		folder.Coverage = observation.CoverageTruncated
	}
	stats := &StatsRecord{SizeBytes: result.SizeBytes, AllocatedBytes: result.AllocatedBytes, LeftOut: result.LeftOut}
	if result.FileCount != nil {
		stats.Count = *result.FileCount
	}
	if result.AllocatedBytes != nil {
		stats.Bytes = *result.AllocatedBytes
	}
	if found.Kind == observation.KindDirectory {
		folder.Exact = found.Exact
		folder.PermissionDeniedCount = found.PermissionDeniedCount
		folder.NestedMountCount = found.NestedMountCount
		folder.SymlinkCount = found.SymlinkCount
		folder.IOErrorCount = found.IOErrorCount
		if found.Stats != nil {
			stats.ModifiedAt = found.Stats.ModifiedAt
		}
	}
	folder.Stats = stats
	return folder
}

// namedUnreadable is the context's error when it is done, and otherwise
// the refusal of a listing named that cannot be opened or read as it was
// recorded, for the reason readRefusal gives err.
func namedUnreadable(ctx context.Context, id extid.StorageID, inventory extid.Payload, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, ErrStorageNotFound) {
		return err
	}
	return namedNotUsable(id, inventory, readRefusal(err), nil)
}
