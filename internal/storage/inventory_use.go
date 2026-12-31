// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"maps"
	"time"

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
	// settled like every other: what it found at each, and where it
	// cannot say that nothing is there (PathRead.Blocked). The write
	// transaction does not call it: it rolls back naming those paths, and
	// its caller reads them outside it and tries again (WithPaths). Nil
	// keeps such a path as it is (not_reached), for its own first read.
	ReadMore func(ctx context.Context, paths []string) (PathRead, error)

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
// the write transaction checks it again. One no longer in use is
// ErrSelectionChanged, one that is gone ErrInventoryNotFound, and another
// storage's INVENTORY_NOT_USABLE with the reason other_storage. With neither,
// the one in use is taken out of use.
type InventorySelection struct {
	Use  *InventoryUse
	Kept *extid.Payload
}

// ErrSelectionChanged is a patch's Kept inventory found out of use by its
// write transaction: another request changed the inventory in use since
// the patch was prepared. The caller prepares the patch again, reading
// the inventory's listing. A use prepared at an older manifest of an inventory
// that is not in use is refused with it too, and writes nothing.
var ErrSelectionChanged = errors.New("the inventory in use changed since the patch was prepared")

// InventoryUseResult is what putting an inventory in use wrote. Changed is
// false when the inventory was in use already or was passed over
// (InventoryImportStore.PutInventoryInUse), and nothing was written.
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

	// UseRefusedEmptyListing is recorded, never answered: a use nobody asked
	// for by name would have put a listing without a file in place of one
	// with files (PrepareAutomaticUse).
	UseRefusedEmptyListing = "empty_listing"

	// UseRefusedSettledByList is recorded, never answered: listInventories
	// settled the listing and put nothing in use.
	UseRefusedSettledByList = "settled_by_list"

	// UseRefusedNotFinished is recorded, never answered: a commit completed the
	// inventory and could not put it in use then.
	UseRefusedNotFinished = "use_not_finished"
)

// UseCauseIncomplete is the cause, beside the reason UseRefusedUnreadable, of a
// listing refused for ErrListingIncomplete. LISTING_FAILED gives the same word
// as the reason of a listing Varve made that ended so.
const UseCauseIncomplete = "incomplete"

// UseCauseUnreadEntries is the cause, beside the reason UseRefusedUnreadable, of
// a listing refused for ErrListingUnreadEntries.
const UseCauseUnreadEntries = "unread_entries"

// CoverageCause is the cause of a refusal for err, why a listing was refused,
// when that is what the listing says it covers, and the error of storage that says
// so: no read takes such a listing, wherever its files are. It is "" and nil for
// any other err.
func CoverageCause(err error) (string, error) {
	switch {
	case errors.Is(err, ErrListingIncomplete):
		return UseCauseIncomplete, ErrListingIncomplete
	case errors.Is(err, ErrListingUnreadEntries):
		return UseCauseUnreadEntries, ErrListingUnreadEntries
	}
	return "", nil
}

// UseNotFinished is the use_error of an inventory that was to be put in use and
// was neither that nor refused.
func UseNotFinished() *InventoryError {
	return &InventoryError{Code: string(codeInventoryNotUsable), Details: map[string]any{"reason": UseRefusedNotFinished}}
}

// UseNotFinished reports whether e, nil for none, is use_not_finished.
func (e *InventoryError) UseNotFinished() bool {
	return e != nil && e.Details["reason"] == UseRefusedNotFinished
}

// OfCoverage reports whether e, nil for none, refuses a listing for what it covers
// (CoverageCause).
func (e *InventoryError) OfCoverage() bool {
	return e != nil && e.Details["reason"] == UseRefusedUnreadable && (e.Details["cause"] == UseCauseIncomplete || e.Details["cause"] == UseCauseUnreadEntries)
}

// CheckUsable refuses putting inventory in use for the storage id, by the
// contract's checks after the inventory is found, in its order: of this
// storage, eligible by scope and origin, and completed.
// PrepareInventoryUse checks whether its listing can be read.
func CheckUsable(id extid.StorageID, inventory InventoryRecord) error {
	switch {
	case inventory.StorageID != id:
		return InventoryNotUsable(id, inventory.ID, UseRefusedOtherStorage, nil)
	case inventory.ScopePrefix != nil && inventory.Origin != OriginImported:
		return InventoryNotUsable(id, inventory.ID, UseRefusedScoped, map[string]any{"scope_prefix": *inventory.ScopePrefix})
	case inventory.Status != InventoryCompleted || inventory.Result == nil:
		return InventoryNotUsable(id, inventory.ID, UseRefusedNotCompleted, nil)
	}
	return nil
}

// CheckPreparedManifest refuses use with ErrSelectionChanged when inventory's
// recorded manifest is not the one use was prepared against (a new version was
// published after the read was prepared). Callers check CheckUsable and
// whether inventory is already in use first: an inventory already in use
// changes nothing.
func (use InventoryUse) CheckPreparedManifest(inventory InventoryRecord) error {
	if inventory.Result == nil || inventory.Result.ManifestSHA256 != use.Handle.ManifestSHA256 {
		return ErrSelectionChanged
	}
	return nil
}

// ListingExtent is what an inventory covers and the time it is current
// through, nil when the record lacks its time. Scoped is one of one prefix.
type ListingExtent struct {
	Scoped         bool
	CurrentThrough *time.Time
}

// Extent is the extent of the inventory's listing.
func (inventory InventoryRecord) Extent() ListingExtent {
	extent := ListingExtent{Scoped: inventory.ScopePrefix != nil}
	if inventory.Result != nil {
		extent.CurrentThrough = new(inventory.Result.CurrentThrough())
	}
	return extent
}

// ImportKeepsInUse reports whether the commit of an imported listing leaves
// inUse, the storage's listing in use, as it is: a listing of the whole
// storage gives way neither to one of a prefix nor to an older one. Putting an
// inventory in use by its ID does not ask this.
func ImportKeepsInUse(imported, inUse ListingExtent) bool {
	return !inUse.Scoped && (imported.Scoped || CompareTimes(imported.CurrentThrough, inUse.CurrentThrough) == TimeEarlier)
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
// Only the reason, and the cause of an unreadable listing with its Bucket, is
// kept: the wire writes the rest from the row.
func UseRefusal(err error) (InventoryError, bool) {
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != codeInventoryNotUsable {
		return InventoryError{}, false
	}
	kept := map[string]any{}
	for _, name := range []string{"reason", "cause", "bucket_storage_id"} {
		if value, given := refusal.Details()[name]; given {
			kept[name] = value
		}
	}
	return InventoryError{Code: string(codeInventoryNotUsable), Details: kept}, true
}

// PrepareAutomaticUse is PrepareInventoryUse for a use nobody asked for by
// name: that of a listing of the storage that completes, or of one committed.
// A listing without a file of the user's (listsFile) is refused with the reason
// empty_listing while the storage has one with files in use, or one whose files
// were not counted: an empty folder left by a disk that is not mounted lists as
// such, and so does a new disk. Only updateStorage with its inventory_id puts it
// in use. One refused for what it covers (OfCoverage) is refused as that: nothing
// puts it in use.
func (service *Refresher) PrepareAutomaticUse(ctx context.Context, inventory UsableInventory, location string) (InventoryUse, error) {
	record := inventory.Record
	if result := record.Result; result != nil && result.FileCount != nil && *result.FileCount == 0 {
		empty := service.checkEmptyUse(ctx, record)
		if empty != nil && result.Coverage == InventoryCoverageFull {
			return InventoryUse{}, empty
		}
		use, err := service.PrepareInventoryUse(ctx, inventory, location)
		if refusal, refused := UseRefusal(err); empty != nil && !(refused && refusal.OfCoverage()) {
			return InventoryUse{}, empty
		}
		return use, err
	}

	use, err := service.PrepareInventoryUse(ctx, inventory, location)
	if err != nil {
		return InventoryUse{}, err
	}
	lists, err := service.listsFile(ctx, record.StorageID, use.Handle)
	if err != nil {
		return InventoryUse{}, unreadable(ctx, record.StorageID, record.ID, err)
	}
	if !lists {
		if err := service.checkEmptyUse(ctx, record); err != nil {
			return InventoryUse{}, err
		}
	}
	return use, nil
}

// checkEmptyUse refuses putting inventory, which lists no file of the user's, in
// the place of one that does.
func (service *Refresher) checkEmptyUse(ctx context.Context, inventory InventoryRecord) error {
	inUse, found, err := service.inUseWithFiles(ctx, inventory.StorageID)
	if err != nil {
		return unreadable(ctx, inventory.StorageID, inventory.ID, err)
	}
	if found && inUse.ID != inventory.ID {
		return InventoryNotUsable(inventory.StorageID, inventory.ID, UseRefusedEmptyListing, nil)
	}
	return nil
}

// PrepareInventoryUse reads, from the listing of inventory at location,
// the root and every path of the storage registered now, as one read that
// began and ended when the listing did; of a whole Bucket's listing of
// more than ScanFileLimit files it reads none, and each keeps the
// observation it has until an inventory analysis (unmeasured). A listing that
// no read of the inventory in use would open is refused first, whatever its size
// (ListingPublication.CheckListing). It writes nothing: the write transaction settles the
// read by refreshPath's rules
// (api/v1/spec/api/refreshPath-publication.md#what-a-read-publishes). A listing that
// cannot be opened or read as recorded is INVENTORY_NOT_USABLE with the
// reason unreadable, and one of a Filesystem whose volume changed with the
// reason volume_changed (checkVolume); cancellation is the context's
// error. The caller has checked the inventory (CheckUsable). The handle
// pins the listing's manifest, and its publication time and recorded space
// from the resolver (ListingPublication). The write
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
		Received:          record.Ownership == InventoryReceived,
	}
	inUse := InventoryInUse{
		ID:                inventoryID,
		Completed:         true,
		Truncated:         result.Coverage != InventoryCoverageFull,
		ListingStartedAt:  result.ListingStartedAt,
		ListingFinishedAt: &result.ListingFinishedAt,
		FromReport:        result.FromReport(),
	}

	binding, err := service.repository.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return InventoryUse{}, unreadable(ctx, id, inventoryID, err)
	}

	published, err := service.resolver.CheckListing(ctx, binding, handle)
	if err != nil {
		return InventoryUse{}, unreadable(ctx, id, inventoryID, err)
	}
	handle.PublishedAt = Instant(published)

	space, err := service.resolver.ListingSpace(ctx, handle)
	if err != nil {
		return InventoryUse{}, unreadable(ctx, id, inventoryID, err)
	}
	handle.Space = space

	if unmeasured(id, handle, result, service.scanFileLimit()) {
		return InventoryUse{StorageID: id, InventoryID: inventoryID, Handle: handle, Read: PathRead{
			StorageID:   id,
			Source:      ObservationSourceInventory,
			InventoryID: &inventoryID,
			Run:         handle.ManifestSHA256,
			BeganAt:     result.ListingStartedAt.UTC(),
			EndedAt:     result.ListingFinishedAt.UTC(),
			FromReport:  result.FromReport(),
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
		ReadMore: func(ctx context.Context, paths []string) (PathRead, error) {
			more, err := service.readInventoryPaths(ctx, id, inventoryID, binding, handle, read.BeganAt, read.EndedAt, paths)
			if err == nil && unplaced {
				leftOut(more.Found)
			}
			return more, err
		},
	}, nil
}

// scanFileLimit is the Bucket scan file limit of the service whose paths
// this refresher refreshes, or ScanFileLimit when no support is supplied.
func (service *Refresher) scanFileLimit() int64 {
	if service.paths == nil {
		return ScanFileLimit
	}
	return service.paths.ScanFileLimit()
}

// unmeasured reports whether putting a listing of a whole Bucket in use
// leaves the root and every registered path unmeasured, each keeping the
// observation it has: one holding more than limit files, whose
// paths the next inventory analyze measures in one read (AnalyzeInventory).
func unmeasured(id extid.StorageID, handle InventoryHandleRecord, result *InventoryResult, limit int64) bool {
	return id.Type == extid.Bucket && handle.ScopePrefix == "" && result.ListingStartedAt != nil &&
		result.FileCount != nil && *result.FileCount > limit
}

// checkVolume refuses conflicting recorded volume IDs before checking
// whether the live root is reachable and fits the listing's top level.
// Each mismatch is INVENTORY_NOT_USABLE with the reason volume_changed.
// A Filesystem that expects no marker skips the marker check. An imported
// scope still has to be placed through the Filesystem's root.
func (service *Refresher) checkVolume(ctx context.Context, id extid.StorageID, inventory extid.Payload, binding RefreshBinding, handle InventoryHandleRecord) error {
	if id.Type != extid.Filesystem || binding.IsRemoteFilesystem() {
		return nil
	}
	if handle.VolumeID != nil {
		filesystem, err := service.repository.GetFilesystemByID(ctx, id.Payload)
		if err != nil {
			return err
		}
		if DifferentVolumeID(handle.VolumeID, filesystem.VolumeID) {
			return InventoryNotUsable(id, inventory, UseRefusedVolumeChanged, nil)
		}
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
	fits, err := service.resolver.ListingOnDevice(ctx, binding, handle, device, root.volumeID)
	if err != nil {
		return unreadable(ctx, id, inventory, err)
	}
	if !fits {
		return InventoryNotUsable(id, inventory, UseRefusedVolumeChanged, nil)
	}
	return nil
}

// readInventoryPaths reads paths, none of them the root, from the listing
// handle names, as one more part of the read PrepareInventoryUse made: the
// PathRead returned holds only what the listing says of them, for
// WithPaths. It reads the listing alone, through binding, and never the
// record. An observer reads the addressed prefix first. The anchor is
// included with the new paths, and retained only if it is itself newly
// registered.
func (service *Refresher) readInventoryPaths(ctx context.Context, id extid.StorageID, inventory extid.Payload, binding RefreshBinding, handle InventoryHandleRecord, beganAt, endedAt time.Time, paths []string) (PathRead, error) {
	observer, err := service.resolveSource(ctx, id, binding, refreshSource{kind: refreshSourceInventory, handle: handle})
	if err != nil {
		return PathRead{}, unreadable(ctx, id, inventory, err)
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
		return PathRead{}, unreadable(ctx, id, inventory, err)
	}

	if !anchorIncluded {
		results = results[1:]
	}
	more := PathRead{
		Path:     scope,
		BeganAt:  beganAt,
		EndedAt:  endedAt,
		Captured: make(map[string]bool, len(paths)),
	}
	for _, path := range paths {
		more.Captured[path] = true
	}
	more.captureResults(results)
	more.populatePathWindows(observer)
	return more, nil
}

// unreadable is the context's error when it is done, a storage that is
// gone, and an internal failure as they are, which say nothing of the listing
// and are recorded as no refusal of it. Any other err is the refusal of a
// listing that cannot be read (readRefusal).
func unreadable(ctx context.Context, id extid.StorageID, inventory extid.Payload, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, ErrStorageNotFound) || internalFailure(err) {
		return err
	}
	reason, more := readRefusal(err)
	return InventoryNotUsable(id, inventory, reason, more)
}

// internalFailure reports whether err is an internal failure of the server
// (an *apierr.Error with code INTERNAL, such as a read of a listing that
// could not be admitted), which says nothing of the listing being read: a
// caller returns it as it is, and never records or reports it as a refusal
// of the listing.
func internalFailure(err error) bool {
	var reported *apierr.Error
	return errors.As(err, &reported) && reported.Code() == apierr.CodeInternal
}

// readRefusal is the reason of INVENTORY_NOT_USABLE for a listing that
// could not be opened or read for err, with any further details: the cause, for
// one inside a Bucket that only clients read (ClientBucketError) and for one
// refused for what it covers (CoverageCause).
func readRefusal(err error) (reason string, more map[string]any) {
	if errors.Is(err, ErrIndexLimit) {
		return UseRefusedIndexLimit, nil
	}
	if inside, ok := errors.AsType[*ClientBucketError](err); ok {
		return UseRefusedUnreadable, map[string]any{"cause": ReasonClientReader, "bucket_storage_id": inside.bucketID()}
	}
	if cause, refused := CoverageCause(err); refused != nil {
		return UseRefusedUnreadable, map[string]any{"cause": cause}
	}
	return UseRefusedUnreadable, nil
}

// WithPaths is read with paths, which it was not asked about before, as
// paths it captured, and with all that more, a read of them from the same
// listing, says of each.
func (read PathRead) WithPaths(paths []string, more PathRead) PathRead {
	read.Captured, read.Found = maps.Clone(read.Captured), maps.Clone(read.Found)
	read.Blocked, read.Unwalked, read.LeftOutByDesign = maps.Clone(read.Blocked), maps.Clone(read.Unwalked), maps.Clone(read.LeftOutByDesign)
	if len(more.PathWindows) > 0 {
		read.PathWindows = maps.Clone(read.PathWindows)
		if read.PathWindows == nil {
			read.PathWindows = make(map[string]ObservationWindow, len(paths))
		}
	}
	if read.Captured == nil {
		read.Captured = make(map[string]bool, len(paths))
	}
	for _, path := range paths {
		read.Captured[path] = true
		var found *ObservationRecord
		if record, ok := more.Found[path]; ok {
			found = &record
		}
		read.note(path, found, more.Blocked[path], more.LeftOutByDesign[path], more.Unwalked[path])
		if window, ok := more.PathWindows[path]; ok {
			read.PathWindows[path] = window
		}
	}
	return read
}
