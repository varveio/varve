// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"maps"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// UsableInventory is an inventory as putting it in use reads it: its
// record and the pins of the objects its listing was read at, nil for a
// listing in a folder.
type UsableInventory struct {
	Record   InventoryRecord
	Snapshot []byte
}

// InventoryUse is putting one inventory of a storage in use, prepared
// before the write transaction that does it: the handle its listing is
// stored under, and the read of the root and every path registered when
// the read began, from that listing
// (api/v1/spec/api/schemas/StoragePatch.md#inventory_id).
type InventoryUse struct {
	StorageID   extid.StorageID
	InventoryID extid.Payload
	Handle      InventoryHandleRecord
	Read        PathRead

	// ReadMore reads, from the same listing, the paths registered after
	// Read captured its own, so that a path registered in between is
	// settled like every other. The write transaction does not call it:
	// it rolls back naming those paths, and its caller reads them outside
	// it and tries again (WithPaths). Nil keeps such a path as it is
	// (not_reached), for its own first read.
	ReadMore func(ctx context.Context, paths []string) (map[string]ObservationRecord, error)

	// ReadMoreInTransaction has the write transaction call ReadMore
	// itself, holding the record: the last resort of a caller whose
	// retries ran out while paths kept being registered.
	ReadMoreInTransaction bool

	// ReadMoreErr is a ReadMore call outside the transaction that failed.
	// The transaction refuses or records it as it would its own, even when
	// the paths it read are no longer registered.
	ReadMoreErr error
}

// InventorySelection is a patch's inventory_id. Use puts that inventory
// in use. Kept is the inventory the patch found in use, read for nothing:
// the write transaction checks again that it is there, the storage's and
// still in use, or refuses with ErrSelectionChanged. With neither, the
// one in use is taken out of use.
type InventorySelection struct {
	Use  *InventoryUse
	Kept *extid.Payload
}

// ErrSelectionChanged is a patch's Kept inventory found out of use by its
// write transaction: another request changed the inventory in use since
// the patch was prepared. The caller prepares the patch again, reading
// the inventory's listing.
var ErrSelectionChanged = errors.New("the inventory in use changed since the patch was prepared")

// InventoryUseResult is what putting an inventory in use wrote. Changed is
// false when the inventory was in use already, and nothing was written.
// Previous is the inventory the transaction took out of use, nil for
// none. Refusal is set, and nothing but the refusal written, when an
// automatic use was refused.
type InventoryUseResult struct {
	Changed  bool
	Previous *extid.Payload
	Refresh  PathRefreshResult
	Refusal  *InventoryError
}

// ErrNotOneFilesystem marks a listing that crossed filesystem boundaries or may have done so.
var ErrNotOneFilesystem = errors.New("listing was not kept to one filesystem")

// The reasons of INVENTORY_NOT_USABLE when an inventory is put in use.
const (
	UseRefusedOtherStorage     = "other_storage"
	UseRefusedScoped           = "scoped"
	UseRefusedNotCompleted     = "not_completed"
	UseRefusedUnreadable       = "unreadable"
	UseRefusedNotOneFilesystem = "not_one_filesystem"
	UseRefusedVolumeChanged    = "volume_changed"
	UseRefusedIndexLimit       = "index_too_large"

	// UseRefusedSettledByList is recorded, never answered: listInventories
	// settled the listing and put nothing in use.
	UseRefusedSettledByList = "settled_by_list"
)

// CheckUsable refuses putting inventory in use for the storage id, by the
// contract's checks after the inventory is found, in its order: of this
// storage, eligible by scope and ownership, and completed.
// PrepareInventoryUse checks whether its listing can be read.
func CheckUsable(id extid.StorageID, inventory InventoryRecord) error {
	switch {
	case inventory.StorageID != id:
		return InventoryNotUsable(id, inventory.ID, UseRefusedOtherStorage, nil)
	case inventory.ScopePrefix != nil && inventory.Ownership != InventoryExternal:
		return InventoryNotUsable(id, inventory.ID, UseRefusedScoped, map[string]any{"scope_prefix": *inventory.ScopePrefix})
	case inventory.Status != InventoryCompleted || inventory.Result == nil:
		return InventoryNotUsable(id, inventory.ID, UseRefusedNotCompleted, nil)
	}
	return nil
}

// InventoryNotUsable is INVENTORY_NOT_USABLE for putting inventory in use
// for the storage id, with reason and any further details.
func InventoryNotUsable(id extid.StorageID, inventory extid.Payload, reason string, more map[string]any) error {
	details := map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(inventory).String(),
		"reason":       reason,
	}
	maps.Copy(details, more)
	return apierr.New(codeInventoryNotUsable, "the inventory cannot be put in use", details)
}

// UseRefusal is the use_error an automatic use records for err, and false
// when err is not a refusal of putting an inventory in use but a failure.
// Only the reason is kept: the wire writes the rest from the row.
func UseRefusal(err error) (InventoryError, bool) {
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != codeInventoryNotUsable {
		return InventoryError{}, false
	}
	return InventoryError{
		Code:    string(codeInventoryNotUsable),
		Details: map[string]any{"reason": refusal.Details()["reason"]},
	}, true
}

// PrepareInventoryUse reads, from the listing of inventory at location,
// the root and every path of the storage registered now, as one read that
// began and ended when the listing did; of a whole Bucket's listing of
// more than ScanFileLimit files it reads none, and each keeps the
// observation it has until an inventory analysis (unmeasured). It writes nothing: the write
// transaction settles the read by refreshPath's rules
// (api/v1/spec/api/refreshPath-publication.md#what-a-read-publishes). A listing that
// cannot be opened or read as recorded is INVENTORY_NOT_USABLE with the
// reason unreadable, and one of a Filesystem whose volume changed with the
// reason volume_changed (checkVolume); cancellation is the context's
// error. The caller has checked the inventory (CheckUsable). The handle
// pins the listing's manifest and, where the resolver reads them
// (ListingPublication), its publication time and recorded space. The write
// transaction stamps the handle. ReadMore uses the storage's current
// binding and truncates what it finds when an external inventory left
// something out (leftOutUnplaced), so the transaction holding the record
// never asks for the binding again.
func (service *Refresher) PrepareInventoryUse(ctx context.Context, inventory UsableInventory, location string) (InventoryUse, error) {
	record := inventory.Record
	id := record.StorageID
	if record.Result == nil {
		return InventoryUse{}, InventoryNotUsable(id, record.ID, UseRefusedNotCompleted, nil)
	}

	inventoryID := record.ID
	result := record.Result
	handle := InventoryHandleRecord{
		InventoryID:       &inventoryID,
		ScopePrefix:       inventoryScopePrefix(record),
		Location:          location,
		PublishedAt:       result.ListingFinishedAt.UTC(),
		ManifestSHA256:    result.ManifestSHA256,
		VolumeID:          result.VolumeID,
		UnreadEntriesOnly: result.UnreadEntriesOnly,
		Snapshot:          append([]byte(nil), inventory.Snapshot...),
		Managed:           record.Ownership == InventoryManaged,
	}
	inUse := InventoryInUse{
		ID:                inventoryID,
		Completed:         true,
		Truncated:         result.Coverage != InventoryCoverageFull,
		ListingStartedAt:  result.ListingStartedAt,
		ListingFinishedAt: &result.ListingFinishedAt,
	}

	binding, err := service.repository.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return InventoryUse{}, unreadable(ctx, id, inventoryID, err)
	}

	if publication, ok := service.resolver.(ListingPublication); ok {
		published, err := publication.ListingPublishedAt(ctx, handle)
		if err != nil {
			return InventoryUse{}, unreadable(ctx, id, inventoryID, err)
		}
		handle.PublishedAt = Instant(published)

		space, err := publication.ListingSpace(ctx, handle)
		if err != nil {
			return InventoryUse{}, unreadable(ctx, id, inventoryID, err)
		}
		handle.Space = space
	}

	if unmeasured(id, handle, result) {
		return InventoryUse{StorageID: id, InventoryID: inventoryID, Handle: handle, Read: PathRead{
			StorageID:   id,
			Source:      ObservationSourceInventory,
			InventoryID: &inventoryID,
			Run:         handle.ManifestSHA256,
			BeganAt:     result.ListingStartedAt.UTC(),
			EndedAt:     result.ListingFinishedAt.UTC(),
			LeftOut:     inUse.Truncated,
			Captured:    map[string]bool{},
		}}, nil
	}

	scope := readUnder
	if handle.ScopePrefix != "" {
		scope = readForScopedUse
	}
	read, err := service.readInventory(ctx, id, handle.ScopePrefix, inUse, handle, scope)
	if errors.Is(err, ErrNotOneFilesystem) {
		return InventoryUse{}, InventoryNotUsable(id, inventoryID, UseRefusedNotOneFilesystem, nil)
	}
	if errors.Is(err, ErrPathRecordNotFound) {
		return InventoryUse{}, err
	}
	if err != nil {
		return InventoryUse{}, unreadable(ctx, id, inventoryID, err)
	}
	if err := service.checkVolume(ctx, id, inventoryID, binding, handle); err != nil {
		return InventoryUse{}, err
	}

	unplaced := inUse.Truncated && record.Ownership != InventoryManaged
	return InventoryUse{
		StorageID:   id,
		InventoryID: inventoryID,
		Handle:      handle,
		Read:        read,
		ReadMore: func(ctx context.Context, paths []string) (map[string]ObservationRecord, error) {
			found, err := service.readInventoryPaths(ctx, id, inventoryID, binding, handle, paths)
			if err == nil && unplaced {
				leftOut(found)
			}
			return found, err
		},
	}, nil
}

// unmeasured reports whether putting a listing of a whole Bucket in use
// leaves the root and every registered path unmeasured, each keeping the
// observation it has: one holding more than ScanFileLimit files, whose
// paths the next inventory analyze measures in one read (AnalyzeInventory).
func unmeasured(id extid.StorageID, handle InventoryHandleRecord, result *InventoryResult) bool {
	return id.Type == extid.Bucket && handle.ScopePrefix == "" && result.ListingStartedAt != nil &&
		result.FileCount != nil && *result.FileCount > ScanFileLimit
}

// checkVolume refuses conflicting recorded volume IDs before checking
// whether the live root is reachable and fits the listing's top level.
// Each mismatch is INVENTORY_NOT_USABLE with the reason volume_changed.
// A Filesystem that expects no marker skips the marker check. An imported
// scope still has to be placed through the Filesystem's root.
func (service *Refresher) checkVolume(ctx context.Context, id extid.StorageID, inventory extid.Payload, binding RefreshBinding, handle InventoryHandleRecord) error {
	if id.Type != extid.Filesystem {
		return nil
	}
	if handle.VolumeID != nil && service.paths != nil {
		filesystem, err := service.paths.repository.GetFilesystemByID(ctx, id.Payload)
		if err != nil {
			return err
		}
		if DifferentVolumeID(handle.VolumeID, filesystem.VolumeID) {
			return InventoryNotUsable(id, inventory, UseRefusedVolumeChanged, nil)
		}
	}

	volume, reads := service.resolver.(ListingVolume)
	if !reads {
		return nil
	}

	root, err := service.paths.CheckReachable(ctx, id)
	var refusal *apierr.Error
	if errors.As(err, &refusal) && refusal.Code() == apierr.CodeFilesystemNotReachable {
		return InventoryNotUsable(id, inventory, UseRefusedVolumeChanged, nil)
	}
	if err != nil || !root.Checked && handle.ScopePrefix == "" && handle.VolumeID == nil {
		return err
	}

	var device *uint64
	if root.Checked {
		device = &root.Device
	}
	fits, err := volume.ListingOnDevice(ctx, binding, handle, device, root.volumeID)
	if err != nil {
		return unreadable(ctx, id, inventory, err)
	}
	if !fits {
		return InventoryNotUsable(id, inventory, UseRefusedVolumeChanged, nil)
	}
	return nil
}

// readInventoryPaths reads paths, none of them the root, from the listing
// handle names, as one more part of the read PrepareInventoryUse made. It
// reads the listing alone, through binding, and never the record. An
// observer reads the addressed prefix first. The anchor is included with
// the new paths, and retained only if it is itself newly registered.
func (service *Refresher) readInventoryPaths(ctx context.Context, id extid.StorageID, inventory extid.Payload, binding RefreshBinding, handle InventoryHandleRecord, paths []string) (map[string]ObservationRecord, error) {
	observer, err := service.resolveSource(ctx, id, binding, refreshSource{kind: refreshSourceInventory, handle: handle})
	if err != nil {
		return nil, unreadable(ctx, id, inventory, err)
	}
	defer closeObserver(observer)

	scope := handle.ScopePrefix
	requested := paths
	anchorIncluded := len(paths) > 0 && paths[0] == scope
	if !anchorIncluded {
		requested = append([]string{scope}, paths...)
	}
	results, err := observation.ObserveMany(ctx, observer, observation.Target{Path: scope}, requested, observation.Limits{})
	if err != nil {
		return nil, unreadable(ctx, id, inventory, err)
	}

	found := foundAt(results)
	if !anchorIncluded {
		delete(found, scope)
	}
	return found, nil
}

// unreadable is the context's error when it is done, a storage that is
// gone as it is, and otherwise the refusal of a listing that cannot be
// read: index_too_large when its key indexes need more memory than a read
// keeps (ErrIndexLimit), else unreadable.
func unreadable(ctx context.Context, id extid.StorageID, inventory extid.Payload, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, ErrStorageNotFound) {
		return err
	}
	return InventoryNotUsable(id, inventory, readRefusal(err), nil)
}

// readRefusal is the reason of INVENTORY_NOT_USABLE for a listing that
// could not be opened or read for err.
func readRefusal(err error) string {
	if errors.Is(err, ErrIndexLimit) {
		return UseRefusedIndexLimit
	}
	return UseRefusedUnreadable
}

// WithPaths is read with the observations found at paths, which it was
// not asked about before, as paths it captured.
func (read PathRead) WithPaths(paths []string, found map[string]ObservationRecord) PathRead {
	read.Captured = maps.Clone(read.Captured)
	read.Found = maps.Clone(read.Found)
	if read.Captured == nil {
		read.Captured = map[string]bool{}
	}
	if read.Found == nil {
		read.Found = map[string]ObservationRecord{}
	}
	for _, path := range paths {
		read.Captured[path] = true
		if record, ok := found[path]; ok {
			read.Found[path] = record
		}
	}
	return read
}
