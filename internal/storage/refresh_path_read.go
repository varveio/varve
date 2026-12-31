// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// pathStorage is what refreshPath's checks read of the storage named
// (api/v1/spec/api/refreshPath-checks.md#the-order-of-the-checks).
type pathStorage struct {
	id           extid.StorageID
	filesystem   FilesystemRecord
	bucket       BucketRecord
	liveListing  bool
	readableHere bool
}

// RefreshPath reads storage again for a path that is not the
// root, from the source the request names or the one refreshPath chooses
// (api/v1/spec/api/refreshPath-source.md#which-source),
// and publishes by refreshPath's rules (PathRead.Settle,
// api/v1/spec/api/refreshPath-publication.md#what-a-read-publishes) in one write
// transaction. The checks run in the contract's order from its path check;
// the caller has checked the body, the storage and the path. path is not
// the root, whose reading is a listing. A read that fails or is canceled
// publishes nothing.
func (service *Refresher) RefreshPath(ctx context.Context, id extid.StorageID, path string, request PathRefreshRequest) (PathRefreshResult, error) {
	target, err := service.pathStorage(ctx, id)
	if err != nil {
		return PathRefreshResult{}, err
	}

	inUse, err := service.UnregisteredRefreshInventory(ctx, id, path)
	if err != nil {
		return PathRefreshResult{}, err
	}
	if inUse != nil {
		if err := CheckUnregisteredMembers(request); err != nil {
			return PathRefreshResult{}, err
		}
		if err := checkRefreshMembers(target, EntrySourceLive, request); err != nil {
			return PathRefreshResult{}, err
		}
		return service.refreshLive(ctx, target, path, request, inUse)
	}

	source := target.chosenSource(request.Source)
	if err := checkRefreshMembers(target, source, request); err != nil {
		return PathRefreshResult{}, err
	}

	if source == EntrySourceInventory {
		return service.refreshFromInventory(ctx, target, path, request)
	}
	return service.refreshLive(ctx, target, path, request, nil)
}

// pathStorage reads the storage named, with whether Varve reads it live
// from here: a Filesystem of the server's machine, or a Bucket.
func (service *Refresher) pathStorage(ctx context.Context, id extid.StorageID) (pathStorage, error) {
	if id.Type == extid.Filesystem {
		filesystem, err := service.repository.GetFilesystemByID(ctx, id.Payload)
		if errors.Is(err, ErrFilesystemNotFound) {
			return pathStorage{}, MapStorageNotFound(id, ErrStorageNotFound)
		}
		if err != nil {
			return pathStorage{}, err
		}
		return pathStorage{id: id, filesystem: filesystem, liveListing: filesystem.LiveListing, readableHere: filesystem.OnRecordMachine}, nil
	}

	bucket, err := service.repository.GetBucketByID(ctx, id.Payload)
	if errors.Is(err, ErrBucketNotFound) {
		return pathStorage{}, MapStorageNotFound(id, ErrStorageNotFound)
	}
	if err != nil {
		return pathStorage{}, err
	}
	return pathStorage{id: id, bucket: bucket, liveListing: bucket.LiveListing, readableHere: true}, nil
}

// chosenSource is the source asked for, else live where the storage is
// read live from here with live listing on, else the inventory.
func (target pathStorage) chosenSource(asked *EntrySource) EntrySource {
	if asked != nil {
		return *asked
	}
	if target.readableHere && target.liveListing {
		return EntrySourceLive
	}
	return EntrySourceInventory
}

// checkRefreshMembers refuses the members the source refuses (check 4):
// anonymous for a Filesystem or from the inventory, the limits from the
// inventory, and expected_inventory_id for a live read.
func checkRefreshMembers(target pathStorage, source EntrySource, request PathRefreshRequest) error {
	switch {
	case request.Anonymous != nil && target.id.Type == extid.Filesystem:
		return refusedMember("anonymous", "only a Bucket is read with or without credentials")
	case request.Anonymous != nil && source == EntrySourceInventory:
		return refusedMember("anonymous", "a read from the inventory reads no provider")
	case request.MaxDuration != nil && source == EntrySourceInventory:
		return refusedMember("max_duration_seconds", "a read from the inventory has no time limit")
	case request.MaxEntries != nil && source == EntrySourceInventory:
		return refusedMember("max_entry_count", "a read from the inventory has no entry limit")
	case request.ExpectedInventoryID != nil && source == EntrySourceLive:
		return refusedMember("expected_inventory_id", "a live read reads no inventory")
	}
	return nil
}

// onOtherMachine is ON_OTHER_MACHINE for a Filesystem of another machine.
func onOtherMachine(target pathStorage) error {
	return apierr.New(apierr.CodeOnOtherMachine, "the Filesystem is on another machine than the server's", map[string]any{
		"machine_id": extid.ID{Type: extid.Machine, Payload: target.filesystem.Machine.ID}.String(),
		"storage_id": target.id.String(),
	})
}

// CheckEntryLimit refuses an entry limit of a refresh below 1, as 0 would be
// none. nil is no limit.
func CheckEntryLimit(count *int64) error {
	if count == nil || *count >= 1 {
		return nil
	}
	return apierr.New(apierr.CodeInvalidRequest, `"max_entry_count" must be at least 1`, map[string]any{"field": "max_entry_count"})
}

func refusedMember(field, why string) error {
	return apierr.New(apierr.CodeInvalidRequest, field+": "+why, map[string]any{"field": field})
}

// InventoryRequiredReason is why an operation is INVENTORY_REQUIRED.
type InventoryRequiredReason string

// The reasons of INVENTORY_REQUIRED.
const (
	// ReasonNoInventory: the read needs the inventory in use, and there is none.
	ReasonNoInventory InventoryRequiredReason = "no_inventory"
	// ReasonLiveListingOff: the read would list the storage live, and its
	// live_listing is off.
	ReasonLiveListingOff InventoryRequiredReason = "live_listing_off"
)

// InventoryRequired is INVENTORY_REQUIRED for reason about owner, the only
// constructor of that error: its details name a storage's ID as storage_id,
// or a machine's as machine_id, and the reason.
func InventoryRequired(owner extid.StorageOrMachineID, reason InventoryRequiredReason, message string) error {
	key := "storage_id"
	if _, machine := owner.Machine(); machine {
		key = "machine_id"
	}
	return apierr.New(apierr.CodeInventoryRequired, message, map[string]any{key: owner.String(), "reason": string(reason)})
}

// InventoryConflict is the refusal of a refresh fenced by the inventory in
// use. Current is nil when that storage has no inventory in use.
func InventoryConflict(id extid.StorageID, expected extid.Payload, current *extid.Payload) error {
	details := map[string]any{
		"storage_id":            id.String(),
		"expected_inventory_id": extid.ID{Type: extid.Inventory, Payload: expected}.String(),
		"inventory_id":          nil,
	}
	message := "the inventory in use is not the one expected"
	if current != nil {
		details["inventory_id"] = extid.ID{Type: extid.Inventory, Payload: *current}.String()
		if *current == expected {
			message = "the inventory in use changed version during the read"
		}
	}
	return apierr.New(apierr.CodeInventoryConflict, message, details)
}

func inventoryNotUsable(id extid.StorageID, inventory extid.Payload) error {
	return inventoryReadRefusal(id, inventory, nil)
}

func inventoryReadRefusal(id extid.StorageID, inventory extid.Payload, cause error) error {
	details := map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.ID{Type: extid.Inventory, Payload: inventory}.String(),
		"reason":       UseRefusedUnreadable,
	}
	_, more := readRefusal(cause)
	maps.Copy(details, more)
	return apierr.Wrap(codeInventoryNotUsable, "the listing of the inventory in use cannot be read", details, cause)
}

// InventoryUnreadable classifies err, why the listing of inventory, the
// inventory in use of id, could not be opened or read, as the refusal a
// caller answers: an *apierr.Error with code INVENTORY_NOT_USABLE and the
// details storage_id, inventory_id and reason. When errors.Is(err,
// ErrIndexLimit), its key indexes need more memory than a read keeps: the
// reason is UseRefusedIndexLimit and the refusal wraps ErrIndexLimit. When err
// is a *ClientBucketError, the refusal wraps it, and the details have the cause
// ReasonClientReader and the Bucket's bucket_storage_id beside the reason
// UseRefusedUnreadable; for a listing refused for what it covers, likewise, with
// its CoverageCause. Otherwise, a nil err included, the reason is UseRefusedUnreadable and
// err is dropped: the refusal wraps nothing, so neither err's identity
// nor its message reaches the caller. An internal failure (internalFailure)
// says nothing of the listing, and is returned as it is.
func InventoryUnreadable(id extid.StorageID, inventory extid.Payload, err error) error {
	if internalFailure(err) {
		return err
	}
	if inside, ok := errors.AsType[*ClientBucketError](err); ok {
		return inventoryReadRefusal(id, inventory, inside)
	}
	if _, refused := CoverageCause(err); refused != nil {
		return inventoryReadRefusal(id, inventory, refused)
	}
	if !errors.Is(err, ErrIndexLimit) {
		return inventoryNotUsable(id, inventory)
	}
	return apierr.Wrap(codeInventoryNotUsable, "the key indexes of the listing of the inventory in use need more memory than a read keeps", map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.ID{Type: extid.Inventory, Payload: inventory}.String(),
		"reason":       UseRefusedIndexLimit,
	}, ErrIndexLimit)
}

// refreshFromInventory reads path and the registered paths under it from
// the inventory in use: it began at its listing's start and ended at its
// listing's end, and left something out when the listing did.
//
// Each read selects the inventory in use again, so that a read whose
// version was replaced before it published (ErrInventoryVersionChanged)
// is made again of the current one, checked again against the inventory
// the request expects.
func (service *Refresher) refreshFromInventory(ctx context.Context, target pathStorage, path string, request PathRefreshRequest) (PathRefreshResult, error) {
	readOnce := func(ctx context.Context) (readAttempt, error) {
		read, err := service.readInventoryInUse(ctx, target.id, path, request)
		return readAttempt{read: read, again: true}, err
	}
	return service.readAndPublish(ctx, EntrySourceInventory, readOnce)
}

// readInventoryInUse is one read of path and the registered paths under it
// from the inventory in use as the record holds it now.
func (service *Refresher) readInventoryInUse(ctx context.Context, id extid.StorageID, path string, request PathRefreshRequest) (PathRead, error) {
	inUse, ok, err := service.repository.InventoryInUse(ctx, id)
	if err != nil {
		return PathRead{}, err
	}
	if !ok {
		return PathRead{}, InventoryRequired(id.Owner(), ReasonNoInventory, "the read needs the inventory in use, and the storage has none")
	}
	if expected := request.ExpectedInventoryID; expected != nil && *expected != inUse.ID {
		return PathRead{}, InventoryConflict(id, *expected, &inUse.ID)
	}
	if inUse.Handle == nil {
		return PathRead{}, inventoryNotUsable(id, inUse.ID)
	}

	read, err := service.ReadInventory(ctx, id, path, inUse, *inUse.Handle)
	if err != nil {
		return PathRead{}, err
	}
	read.RequireFull = request.RequireFull != nil && *request.RequireFull
	return read, nil
}

// ReadInventory reads path, the root included, and every registered path
// under it, as registered now, from inventory, whose listing handle names:
// a read that began at the listing's start, ended at its end, and left
// something out when the listing did. It publishes nothing; the caller
// settles the read (PathRead.Settle) in the transaction that writes it. A
// listing that cannot be opened or read as recorded, or a handle that does
// not name inventory, is INVENTORY_NOT_USABLE; a version the record
// replaced before it could be opened is ErrInventoryVersionChanged. An
// internal failure is returned as it is, and
// cancellation is the context's error.
func (service *Refresher) ReadInventory(ctx context.Context, id extid.StorageID, path string, inventory InventoryInUse, handle InventoryHandleRecord) (PathRead, error) {
	return service.readInventory(ctx, id, path, inventory, handle, readUnder)
}

// PathWindowObserver is an optional interface implemented by inventory
// observation.MultiSource implementations whose listing carries surviving
// RefreshedRanges, reporting the honest [From, At] evidence window for one
// path. Live observers and base-only observers need not implement it; when
// absent, callers keep the read's [BeganAt, EndedAt] window.
type PathWindowObserver interface {
	PathWindow(path string, kind observation.Kind, baseStart, baseEnd *time.Time) (ObservationWindow, bool)
}

// readInventory is ReadInventory of the paths scope names.
func (service *Refresher) readInventory(ctx context.Context, id extid.StorageID, path string, inventory InventoryInUse, handle InventoryHandleRecord, scope readScope) (PathRead, error) {
	if handle.InventoryID == nil || *handle.InventoryID != inventory.ID || !inventory.Completed || inventory.ListingStartedAt == nil || inventory.ListingFinishedAt == nil {
		return PathRead{}, inventoryNotUsable(id, inventory.ID)
	}
	observer, err := service.openInventory(ctx, id, handle)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return PathRead{}, ctxErr
		}
		if errors.Is(err, ErrInventoryVersionChanged) {
			return PathRead{}, err
		}
		if errors.Is(err, ErrNotOneFilesystem) {
			return PathRead{}, inventoryReadRefusal(id, inventory.ID, ErrNotOneFilesystem)
		}
		return PathRead{}, InventoryUnreadable(id, inventory.ID, err)
	}
	defer closeObserver(observer)
	if err := CheckInventoryScope(id, handle, path); err != nil {
		return PathRead{}, err
	}

	inventoryID := inventory.ID
	read := PathRead{
		StorageID:   id,
		Path:        path,
		Source:      ObservationSourceInventory,
		InventoryID: &inventoryID,
		Run:         handle.ManifestSHA256,
		BeganAt:     inventory.ListingStartedAt.UTC(),
		EndedAt:     inventory.ListingFinishedAt.UTC(),
		FromReport:  inventory.FromReport,
		LeftOut:     inventory.Truncated,
	}
	results, err := service.observe(ctx, &read, observer, observation.Limits{}, scope)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return PathRead{}, ctxErr
		}
		if errors.Is(err, ErrPathRecordNotFound) {
			return PathRead{}, err
		}
		return PathRead{}, InventoryUnreadable(id, inventory.ID, err)
	}
	read.captureResults(results)
	read.populatePathWindows(observer)

	if read.LeftOut {
		ownership, err := service.inventoryOwnership(ctx, inventory.ID)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return PathRead{}, ctxErr
			}
			return PathRead{}, InventoryUnreadable(id, inventory.ID, err)
		}
		applyInventoryCoverage(read, ownership)
	}
	return read, nil
}

// populatePathWindows clears per-result observation timestamps on read.Found
// (preventing base-only manifest publication times from overriding read's
// [BeganAt, EndedAt]) and fills read.PathWindows from observer when observer
// implements PathWindowObserver.
func (read *PathRead) populatePathWindows(observer observation.MultiSource) {
	for foundPath, record := range read.Found {
		record.ObservedFrom = nil
		record.ObservedAt = time.Time{}
		read.Found[foundPath] = record
	}
	windowed, ok := observer.(PathWindowObserver)
	if !ok {
		return
	}
	var baseStart, baseEnd *time.Time
	if !read.BeganAt.IsZero() {
		baseStart = &read.BeganAt
	}
	if !read.EndedAt.IsZero() {
		baseEnd = &read.EndedAt
	}
	for capturedPath := range read.Captured {
		var kind observation.Kind
		if found, exists := read.Found[capturedPath]; exists {
			kind = found.Kind
		}
		if window, hasWindow := windowed.PathWindow(capturedPath, kind, baseStart, baseEnd); hasWindow {
			if read.PathWindows == nil {
				read.PathWindows = make(map[string]ObservationWindow, len(read.Captured))
			}
			read.PathWindows[capturedPath] = window
		}
	}
}

// applyInventoryCoverage truncates every found path when a listing left
// something out and may not record where. Managed listings record where,
// so their reader truncates only the paths at or above the omission.
func applyInventoryCoverage(read PathRead, ownership InventoryOwnership) {
	if read.LeftOut && ownership != InventoryManaged {
		leftOut(read.Found)
	}
}

// inventoryOwnership reads who owns the inventory id names.
func (service *Refresher) inventoryOwnership(ctx context.Context, id extid.Payload) (InventoryOwnership, error) {
	record, err := service.repository.GetInventoryRecord(ctx, id)
	return record.Ownership, err
}

// openInventory binds the reader of the inventory handle names.
func (service *Refresher) openInventory(ctx context.Context, id extid.StorageID, handle InventoryHandleRecord) (observation.MultiSource, error) {
	binding, err := service.repository.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return nil, err
	}
	observer, err := service.resolveSource(ctx, id, binding, refreshSource{kind: refreshSourceInventory, handle: handle})
	return observer, err
}

// refreshLive reads path and the registered paths under it from the
// storage itself, after the checks of *Live or the inventory*
// (api/v1/spec/api/schemas/Storage.md#live_listing): a storage the server
// reads, live_listing, and a Filesystem that can be reached.
// The read began before the paths it reads were captured and ended when
// the walk or the listing did; it left something out when the path named
// was not reached or is truncated.
func (service *Refresher) refreshLive(ctx context.Context, target pathStorage, path string, request PathRefreshRequest, inUse *InventoryInUse) (PathRefreshResult, error) {
	id := target.id
	if id.Type == extid.Filesystem && target.filesystem.IsRemote() {
		return PathRefreshResult{}, RemoteFilesystemNotLiveListable(id, *target.filesystem.Remote)
	}
	if id.Type == extid.Filesystem && !target.filesystem.OnRecordMachine {
		return PathRefreshResult{}, onOtherMachine(target)
	}
	if err := service.paths.Placement().CheckServerRead(target.bucket); err != nil {
		return PathRefreshResult{}, err
	}
	if !target.liveListing {
		return PathRefreshResult{}, InventoryRequired(id.Owner(), ReasonLiveListingOff, "a live read needs live_listing on")
	}
	reachable, err := service.paths.CheckReachable(ctx, id)
	if err != nil {
		return PathRefreshResult{}, err
	}

	binding, err := service.repository.InventoryListingBinding(ctx, id)
	if err != nil {
		return PathRefreshResult{}, err
	}
	if request.Anonymous != nil && *request.Anonymous {
		binding = binding.Anonymously()
	}
	observer, err := service.resolver.Resolve(ctx, id, binding)
	if err != nil {
		return PathRefreshResult{}, BucketUnreachable(id, err)
	}
	defer closeObserver(observer)

	var deadline time.Time
	if request.MaxDuration != nil {
		deadline = service.now().Add(*request.MaxDuration)
	}
	writer := service.rangeVersion(request, observer)
	if inUse != nil {
		return service.refreshUnregistered(ctx, target, path, request, *inUse, reachable, observer, writer)
	}
	readOnce := func(ctx context.Context) (readAttempt, error) {
		again := func() bool { return deadline.IsZero() || service.now().Before(deadline) }
		captured, err := service.captureRange(ctx, id, path, writer)
		if err != nil {
			return readAttempt{again: again()}, err
		}

		read, err := service.readLive(ctx, target, path, request, observer, deadline, readUnder)
		if err != nil {
			return readAttempt{}, err
		}
		if err := service.paths.RecheckReachable(ctx, reachable); err != nil {
			return readAttempt{}, err
		}
		attempt := readAttempt{read: read, again: again()}
		if captured {
			attempt.version, err = service.prepareVersion(ctx, writer, read)
		}
		return attempt, err
	}
	return service.readAndPublish(ctx, EntrySourceLive, readOnce)
}

// readLive is one live read of the paths scope names, stopped by the
// request's entry limit and by deadline when it is set. It began and ended
// when the observer's walk or listing did; it left something out when the
// path named was not reached or is truncated. A Bucket's provider that
// refuses or cannot be reached is STORAGE_UNREACHABLE, and a read its
// lister cannot vouch for (ErrNotListable) STORAGE_NOT_LISTABLE. Beside a path
// without a file, it looks whether the storage has one (FoundStorageEmpty), but
// for a path's first observation, which replaces nothing.
func (service *Refresher) readLive(ctx context.Context, target pathStorage, path string, request PathRefreshRequest, observer observation.MultiSource, deadline time.Time, scope readScope) (PathRead, error) {
	id := target.id
	read := PathRead{
		StorageID:   id,
		Path:        path,
		Source:      ObservationSourceLive,
		RequireFull: request.RequireFull != nil && *request.RequireFull,
	}
	remaining := func() time.Duration {
		if deadline.IsZero() {
			return 0
		}
		// At least a nanosecond: a limit of zero would be none.
		return max(deadline.Sub(service.now()), time.Nanosecond)
	}
	limits := observation.Limits{MaxDuration: remaining()}
	if request.MaxEntries != nil {
		limits.MaxEntries = *request.MaxEntries
	}

	began := Instant(service.now())
	results, err := service.observe(ctx, &read, observer, limits, scope)
	ended := Instant(service.now())
	if err == nil && scope != readAlone {
		read.StorageEmpty, err = FoundStorageEmpty(ctx, id.Type, observer, results, remaining())
	}
	var failure *apierr.Error
	switch {
	case errors.As(err, &failure) && failure.Code() == apierr.CodeNoMeaningfulResult:
		// A limit stopped the read before it had found anything at the
		// path named: it found nothing and left something out.
		results = nil
	case id.Type == extid.Filesystem && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrFilesystemRootNotOpened)):
		return PathRead{}, apierr.New(apierr.CodeStorageUnreachable, "the Filesystem's folder cannot be opened", map[string]any{
			"storage_id": id.String(),
			"reason":     "not_a_mount",
		})
	case id.Type == extid.Bucket && errors.Is(err, ErrNotListable):
		return PathRead{}, readNotListable(id, target.bucket)
	case err != nil:
		return PathRead{}, BucketUnreachable(id, err)
	}

	read.BeganAt, read.EndedAt = readWindow(results, began, ended)
	return read.WithResults(results, scope == readForUnregisteredRefresh)
}

// WithResults is read with results in place of what it found before: a live
// read's of the path named, then of each path it serves. unregistered says that
// the path named is not registered (forUnregisteredTarget).
func (read PathRead) WithResults(results []observation.TargetResult, unregistered bool) (PathRead, error) {
	read.Blocked, read.Unwalked, read.LeftOutByDesign = nil, nil, nil
	read.captureResults(results)
	read.LeftOut = len(results) == 0 || !results[0].Meaningful || results[0].Result.Coverage != observation.CoverageFull
	if !unregistered {
		return read, nil
	}
	var named observation.Kind
	if len(results) > 0 && results[0].Meaningful {
		named = results[0].Result.Kind
	}
	return read.forUnregisteredTarget(named)
}

// readWindow is when a live read began and ended, as Instants: as its
// observer timed its walk or listing, from the start of the first to the
// end of the last, stop included; else as sampled around the call when the
// observer gave no times.
func readWindow(results []observation.TargetResult, began, ended time.Time) (time.Time, time.Time) {
	var first, last time.Time
	for _, result := range results {
		if started := result.Result.StartedAt; !started.IsZero() && (first.IsZero() || started.Before(first)) {
			first = started
		}
		if observed := result.Result.ObservedAt; observed.After(last) {
			last = observed
		}
	}
	if first.IsZero() || last.IsZero() {
		return began, ended
	}
	return Instant(first), Instant(last)
}

// maxReadAttempts is how many reads one refresh makes at most when paths
// are registered under the path named while it reads, or the version of
// the inventory it reads, or writes its read into, is replaced.
const maxReadAttempts = 3

// readAttempt is one read of a refresh, ready to publish: the read, the
// version of the inventory in use it was written into, nil when it was
// written into none, and whether the refresh may read again.
type readAttempt struct {
	read    PathRead
	version *InventoryVersionUpdate
	again   bool
}

// readAndPublish publishes what readOnce reads. A read that published
// nothing because a path was registered under or above the path named
// after it captured its paths (errPathRegisteredDuringRead), or because the
// version of the inventory it read, or was written into, was replaced
// (ErrInventoryVersionChanged), is made again, as is a read whose version
// was replaced before it could be opened, while readOnce says another read
// may start and at most maxReadAttempts reads in all. No read is published
// twice, and a version that was not published is dropped: the next read
// walks again and writes its own against the version now current. Past
// those attempts, the last read publishes with a path registered under it
// kept as not_reached; a version still replaced is UNAVAILABLE.
func (service *Refresher) readAndPublish(ctx context.Context, source EntrySource, readOnce func(context.Context) (readAttempt, error)) (PathRefreshResult, error) {
	for count := 1; ; count++ {
		attempt, err := readOnce(ctx)
		canRetry := attempt.again && count < maxReadAttempts
		if errors.Is(err, ErrInventoryVersionChanged) && canRetry {
			continue
		}
		if err != nil {
			return PathRefreshResult{}, versionKeptChanging(err)
		}

		result, err := service.publishAttempt(ctx, attempt, source, !canRetry)
		if err == nil {
			return result, nil
		}
		if canRetry && (errors.Is(err, errPathRegisteredDuringRead) || errors.Is(err, ErrInventoryVersionChanged)) {
			continue
		}
		return PathRefreshResult{}, versionKeptChanging(err)
	}
}

// publishAttempt publishes one read, as a version of the inventory in use
// when it was written into one. On the last attempt a refresh may make
// (last), a read refused for a path registered under it while it read is
// published again with that path kept as not_reached.
func (service *Refresher) publishAttempt(ctx context.Context, attempt readAttempt, source EntrySource, last bool) (PathRefreshResult, error) {
	result, err := service.publishOnce(ctx, attempt, source)
	if errors.Is(err, errPathRegisteredDuringRead) && last {
		attempt.read.KeepUncaptured = true
		if attempt.version != nil {
			attempt.version.Read.KeepUncaptured = true
		}
		result, err = service.publishOnce(ctx, attempt, source)
	}
	return result, err
}

// publishOnce writes the attempt's version, or its read alone.
func (service *Refresher) publishOnce(ctx context.Context, attempt readAttempt, source EntrySource) (PathRefreshResult, error) {
	if attempt.version != nil {
		// The answer is a live read's: the folder was read from storage.
		return service.publishRead(ctx, attempt.version.Read, attempt.version)
	}
	result, err := service.publishRead(ctx, attempt.read, nil)
	if err != nil {
		return PathRefreshResult{}, err
	}
	result.Source = source
	return result, nil
}

// versionKeptChanging is err, or UNAVAILABLE when it is a version of the
// inventory in use replaced, or a path registered above a read written
// into that inventory, on the last read a refresh may make.
func versionKeptChanging(err error) error {
	if errors.Is(err, ErrInventoryVersionChanged) || errors.Is(err, errPathRegisteredDuringRead) {
		return apierr.Wrap(apierr.CodeUnavailable, "the inventory in use kept changing while the refresh read it; refresh again", nil, err)
	}
	return err
}

// readScope is which paths one read observes.
type readScope int

const (
	// readUnder reads the path named and the registered paths under it.
	readUnder readScope = iota

	// readAlone reads the path named only, as its first observation does.
	readAlone

	// readForScopedUse can read the listing's folder or prefix even when
	// that anchor has no registered path of its own.
	readForScopedUse

	// readForUnregisteredRefresh reads an anchor without requiring a row.
	readForUnregisteredRefresh
)

// BucketUnreachableError is a Bucket's provider that refused a live read
// or could not be reached, for a reason the contract names: access_denied,
// not_found, network, host_not_found or region_redirect. It carries no provider message;
// Err does.
type BucketUnreachableError struct {
	Reason string

	// Host is, for host_not_found, the host from the Bucket's settings
	// that the resolver said does not exist; "" otherwise.
	Host string

	// Region is the reported S3 region for region_redirect, when known.
	Region string

	Err error
}

// Error names the reason only.
func (err *BucketUnreachableError) Error() string {
	return "bucket unreachable: " + err.Reason
}

// Unwrap returns the provider's failure.
func (err *BucketUnreachableError) Unwrap() error {
	return err.Err
}

// BucketUnreachable is STORAGE_UNREACHABLE for err when a Bucket's
// provider failed it with a BucketUnreachableError, and err otherwise.
func BucketUnreachable(id extid.StorageID, err error) error {
	var unreachable *BucketUnreachableError
	if id.Type != extid.Bucket || !errors.As(err, &unreachable) {
		return err
	}
	details := map[string]any{
		"storage_id": id.String(),
		"reason":     unreachable.Reason,
	}
	if unreachable.Host != "" {
		details["host"] = unreachable.Host
	}

	message := "the Bucket cannot be reached"
	if unreachable.Reason == "region_redirect" {
		message = RegionRedirectMessage(unreachable.Region)
		if unreachable.Region != "" {
			details["region"] = unreachable.Region
		}
	}
	return apierr.Wrap(apierr.CodeStorageUnreachable, message, details, err)
}

// observe captures the paths scope names, as registered now, and reads
// them all in one read: the path named, and with readUnder the
// registered paths under it.
func (service *Refresher) observe(ctx context.Context, read *PathRead, observer observation.MultiSource, limits observation.Limits, scope readScope) ([]observation.TargetResult, error) {
	if scope == readAlone {
		read.Captured = map[string]bool{read.Path: true}
		return observation.ObserveMany(ctx, observer, observation.Target{Path: read.Path}, []string{read.Path}, limits)
	}

	rows, err := service.repository.RegisteredPathsUnder(ctx, read.StorageID, read.Path)
	if err != nil {
		return nil, err
	}
	hasAnchorRow := len(rows) > 0 && rows[0].Path == read.Path
	anchorRegistered := hasAnchorRow && !rows[0].Automatic
	if !anchorRegistered && scope == readUnder {
		return nil, ErrPathRecordNotFound
	}

	read.Captured = make(map[string]bool, len(rows))
	paths := make([]string, 0, len(rows)+1)
	if !hasAnchorRow {
		paths = append(paths, read.Path)
	}
	for _, row := range rows {
		paths = append(paths, row.Path)
		read.Captured[row.Path] = true
	}
	return observation.ObserveMany(ctx, observer, observation.Target{Path: read.Path}, paths, limits)
}

// captureResults records the observations and the targets where absence cannot be determined.
func (read *PathRead) captureResults(results []observation.TargetResult) {
	read.Found = foundAt(results)
	for _, result := range results {
		read.note(result.Path, nil, result.Blocked, result.LeftOutByDesign, result.Unwalked)
	}
}

// note records what the read found at path, nil for nothing. blocked says that
// it cannot determine absence there, and unwalked that its lookup alone found
// it, which is never so of the path named.
func (read *PathRead) note(path string, found *ObservationRecord, blocked, leftOutByDesign, unwalked bool) {
	if found != nil {
		if read.Found == nil {
			read.Found = make(map[string]ObservationRecord)
		}
		read.Found[path] = *found
	}
	if blocked {
		if read.Blocked == nil {
			read.Blocked = make(map[string]bool)
		}
		read.Blocked[path] = true
	}
	if leftOutByDesign {
		if read.LeftOutByDesign == nil {
			read.LeftOutByDesign = make(map[string]bool)
		}
		read.LeftOutByDesign[path] = true
	}
	if unwalked && path != read.Path {
		if read.Unwalked == nil {
			read.Unwalked = make(map[string]bool)
		}
		read.Unwalked[path] = true
	}
}

// forUnregisteredTarget is read, of a folder or prefix that is not registered,
// as it publishes: with no row for its path, and only what its walk reached
// (walkedOnly). named is the kind found at the path, "" when it was not
// reached. A Filesystem path found to be no folder is ErrPathRecordNotFound.
func (read PathRead) forUnregisteredTarget(named observation.Kind) (PathRead, error) {
	if named != "" && read.StorageID.Type == extid.Filesystem && named != observation.KindDirectory {
		return PathRead{}, ErrPathRecordNotFound
	}
	read.UnregisteredTarget = true
	delete(read.Captured, read.Path)
	return read.walkedOnly(), nil
}

// walkedOnly is read with each path its walk never handed on
// (PathRead.Unwalked) kept as it is (not_reached), when the read left
// something out: such a path lies where the walk could not list, as
// inside a folder that can be searched but not listed, and what its
// lookup found is no part of what the walk read, nor of a version of the
// inventory written from the walk.
func (read PathRead) walkedOnly() PathRead {
	if !read.LeftOut || len(read.Unwalked) == 0 {
		return read
	}

	read.Found, read.Blocked = maps.Clone(read.Found), maps.Clone(read.Blocked)
	if read.Blocked == nil {
		read.Blocked = make(map[string]bool, len(read.Unwalked))
	}
	for path := range read.Unwalked {
		delete(read.Found, path)
		read.Blocked[path] = true
	}
	return read
}

// foundAt is the observation of each path at which a read found
// something: a result it reached that is not absent.
func foundAt(results []observation.TargetResult) map[string]ObservationRecord {
	found := make(map[string]ObservationRecord, len(results))
	for _, result := range results {
		if result.Meaningful && result.Result.Kind != observation.KindAbsent {
			found[result.Path] = observationRecord(result.Result)
		}
	}
	return found
}
