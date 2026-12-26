// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
)

var (
	// errNotVersioned declines an inventory in use that takes no version
	// written here: one no browser serves, or whose files are remote or
	// neither Varve's own nor received.
	errNotVersioned = errors.New("the inventory in use takes no version written here")

	// errReadNotWhole declines a read that is not the complete read of the
	// path the capture was armed for.
	errReadNotWhole = errors.New("the read is not a complete read of the captured range")
)

// versionRanges is what writing a live read into a version of the
// inventory in use asks of the storage's kind, beside its live observer:
// a Filesystem's, whose ranges are folders (filesystemRanges), or a
// Bucket's, whose ranges are key prefixes (bucketRanges). Everything else
// of the flow is the same for both.
type versionRanges interface {
	observation.MultiSource

	// refusal is why a listing of the storage, which use admitted, takes
	// no version written here; nil when it may.
	refusal(metadata reader.Metadata) error

	// arm hands the walk of the next read of path, when it walks the range
	// path names, to prepare; listed reads the version armed against. The
	// capture says, once the read has ended, which range swath replaced
	// and whether the read walked it whole.
	arm(ctx context.Context, path string, listed swathsource.Inventory, prepare *rangePrepare) (rangeCapture, error)

	// disarm drops what arm armed.
	disarm()

	// key is the key at or under which the listing holds what a registered
	// path's figure counts.
	key(path string) string

	// replaced sums, at or under each of keys, the rows the version hides,
	// read from the version it replaces, and the rows of its patch, read
	// from the new one: those of the range at prefix, or of the ranges
	// swath names (versionMeasure.replaced).
	replaced(ctx context.Context, measure versionMeasure, prefix string, keys []string) (hidden, patch replacedRows, err error)

	// keepsOthers reports whether a path that holds none of the replaced
	// keys reads in the new version as it read in the version replaced,
	// so that its saved figure of that version is the new version's too
	// (storage.InventoryVersionUpdate.KeepsOthers).
	keepsOthers(ctx context.Context, measure versionMeasure) (bool, error)

	// measured measures each of paths from the new version's rows, as a refresh
	// from the inventory does. The first path is at or above every other. With
	// read, each is as the read written into the version read it
	// (localfs.Inventory.Read). A path the listing does not hold is not
	// meaningful.
	measured(ctx context.Context, measure versionMeasure, paths []string, read bool) ([]observation.TargetResult, error)

	// scopes are the keys of the ranges a read of path, armed by prepare
	// against listed, may walk, and whether listed holds a folder at path. It
	// arms nothing.
	scopes(ctx context.Context, path string, listed swathsource.Inventory, prepare *rangePrepare) ([]string, bool, error)
}

// rangeCapture is one armed read's capture of its range.
type rangeCapture interface {
	// Prefix is the key of the range the read walked through prepare.
	Prefix() string

	// Err is nil when the read walked that range through prepare and
	// finished the walk.
	Err() error
}

// versionObserver is the live observer of a Filesystem on this machine or
// of a Bucket that can also write its read of one folder or prefix into
// the storage's inventory in use, as a new version of that inventory
// (storage.RangeVersionWriter). A read it was not armed for is the live
// observer's own.
//
// One refresh uses it at a time: CaptureRange, the read, PrepareVersion.
type versionObserver struct {
	versionRanges
	inventories *inventoryBrowser
	limits      *settings
	binding     storage.RefreshBinding

	// client is true for a client's refresh patch (OfferInventoryBase or
	// PatchWriter), where group-2 I/O failures return an error instead of
	// silently declining the patch.
	client bool

	// armed is the capture of the read in flight; nil between reads.
	armed *versionCapture

	// count is the count the next prepared version is to make
	// (storage.VersionCounter), nil for none.
	count *storage.VersionCountRequest

	// declined is why the last armed read was written into no version, nil
	// when it was, or when none was armed since.
	declined error
}

// versionCapture is one read's capture: the version of the inventory it was
// armed against, held open, and the version its walk is written into.
type versionCapture struct {
	limits *settings
	// admission gives back the capture's turn (Options.Admit), held from
	// before the listing is read until the capture is released, so that
	// the figures of its version are measured in it
	// (versionCapture.figures). admitted is the context returned by
	// AdmitRead, whose deadline bounds the capture's work.
	admission func()
	admitted  context.Context
	id        extid.StorageID
	path      string
	inventory storage.InventoryInUse
	handle    storage.InventoryHandleRecord
	source    inventorySource
	lease     *inventoryLease

	// elsewhere is whether the storage is a Filesystem of another machine: its
	// root is never opened here.
	elsewhere bool

	// versions is the inventory's owner lock, held shared while swath
	// writes the version and its figures are measured, so that a removal of
	// the inventory's files waits for it (swathlist.LockVersions); nil once
	// let go.
	versions *swathlist.Lock

	// listed reads the rows of the version armed against.
	listed swathsource.Inventory

	// captured is the read's capture of its range, whose walk version
	// writes into the inventory's folder.
	captured rangeCapture
	version  *rangePrepare

	// totalsSummed is whether prepare summed the inventory's totals again
	// from every row, for the record of how the version was settled
	// (logVersion).
	totalsSummed bool

	// count is the count of the range replaced that the version is to
	// make (versionFigures.counted), nil for none.
	count *storage.VersionCountRequest
}

// CaptureRange arms the next read, of path, against the version of
// inventory its handle records. It declines, arming nothing, an inventory
// that takes no version written here (errNotVersioned), one that cannot
// feed a refresh (versionRanges.refusal), a path whose read walks no
// range, and one that cannot be opened as recorded. A recorded version
// that is gone while the record names a later one is
// storage.ErrInventoryVersionChanged. The capture
// takes the inventory's versions lock before it is admitted (Options.Admit),
// so that it never holds an admission while it waits for the lock. Nothing of
// the listing is read before that.
func (observer *versionObserver) CaptureRange(ctx context.Context, id extid.StorageID, path string, inventory storage.InventoryInUse, mode storage.CaptureMode) (bool, error) {
	observer.disarm()
	observer.declined = nil

	capture, err := observer.openCapture(ctx, id, path, inventory, mode)
	var unadmitted admissionFailure
	var patchRefusal *storage.PatchRefusal
	var apiFailure *apierr.Error
	switch {
	case ctx.Err() != nil:
		if capture != nil {
			defer observer.versionRanges.disarm()
			capture.release()
		}
		return false, context.Cause(ctx)
	case errors.As(err, &unadmitted):
		return false, unadmitted.err
	case errors.As(err, &patchRefusal):
		return false, patchRefusal.APIError()
	case errors.Is(err, storage.ErrInventoryVersionChanged):
		return false, err
	case errors.Is(err, swathlist.ErrVersionLock):
		return false, apierr.Wrap(apierr.CodeUnavailable, "could not lock the inventory for refresh", nil, err)
	case err != nil && observer.client:
		if reason, declines := declinesPatch(err); declines {
			observer.declined = err
			observer.inventories.logPatchDeclined(ctx, reason)
			return false, nil
		}
		if errors.As(err, &apiFailure) {
			return false, apiFailure
		}
		return false, clientPatchError(err)
	case err != nil:
		observer.declined = err
		return false, nil
	}

	observer.armed = capture
	return true, nil
}

// openCapture holds the inventory's versions against its removal, leases
// the version of inventory its handle records, and arms the capture of
// path against it. An inventory whose files are being removed, or are
// gone, takes no version. It is admitted (Options.Admit) once it holds
// the versions, and the capture holds that admission; a failure to be
// admitted is an admissionFailure. Until the capture is armed, a failure
// or a panic gives back its lease, its admission and the versions.
func (observer *versionObserver) openCapture(ctx context.Context, id extid.StorageID, path string, inventory storage.InventoryInUse, mode storage.CaptureMode) (_ *versionCapture, err error) {
	var versions *swathlist.Lock
	var release func()
	var capture *versionCapture
	armed := false
	defer func() {
		switch {
		case armed:
		case capture != nil:
			defer observer.versionRanges.disarm()
			capture.release()
		default:
			if versions != nil {
				defer func() { err = errors.Join(err, versions.Close()) }()
			}
			if release != nil {
				release()
			}
		}
	}()
	if observer.inventories == nil || inventory.Handle == nil || !(inventory.Handle.Managed || inventory.Handle.Received) || RemoteLocation(inventory.Handle.Location) {
		return nil, errNotVersioned
	}
	handle := *inventory.Handle
	source, err := bindingInventorySource(observer.binding)
	if err != nil {
		return nil, err
	}

	versions, err = observer.lockVersions(ctx, handle.Location)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errLockMissing{err: err}
		}
		return nil, err
	}
	if ranges, ok := observer.versionRanges.(*clientRanges); ok && ranges.patch != nil {
		if err := ranges.readPatch(); err != nil {
			return nil, err
		}
	}
	var readCtx context.Context
	if readCtx, release, err = observer.limits.admit(ctx); err != nil {
		return nil, admissionFailure{err: err}
	}
	if readCtx.Err() != nil && ctx.Err() == nil {
		return nil, admissionFailure{err: context.Cause(readCtx)}
	}
	lease, err := observer.inventories.acquire(readCtx, source, id, handle)
	if err != nil {
		if readCtx.Err() != nil && ctx.Err() == nil {
			return nil, admissionFailure{err: context.Cause(readCtx)}
		}
		return nil, err
	}
	elsewhere := observer.binding.Kind() == storage.RefreshBindingFilesystem && !observer.binding.OnThisMachine()
	capture = &versionCapture{id: id, path: path, inventory: inventory, handle: handle, source: source, lease: lease, elsewhere: elsewhere, versions: versions, limits: observer.limits, admission: release, admitted: readCtx}
	if err := capture.open(readCtx, observer.versionRanges, mode); err != nil {
		if readCtx.Err() != nil && ctx.Err() == nil {
			return nil, admissionFailure{err: context.Cause(readCtx)}
		}
		return nil, err
	}
	if readCtx.Err() != nil && ctx.Err() == nil {
		return nil, admissionFailure{err: context.Cause(readCtx)}
	}
	armed = true
	return capture, nil
}

func (observer *versionObserver) lockVersions(ctx context.Context, location string) (*swathlist.Lock, error) {
	if observer.limits != nil && observer.limits.listingHomeFolder != nil && observer.limits.listingHome != "" {
		rel, ok := relativeUnderHome(observer.limits.listingHome, location)
		if !ok {
			return nil, fmt.Errorf("%w: inventory location is outside listing home", swathlist.ErrVersionLock)
		}
		return swathlist.LockVersionsIn(ctx, observer.limits.listingHomeFolder, rel)
	}
	return swathlist.LockVersions(ctx, location)
}

// open checks the leased version and arms the read's capture, whose walk
// is written into a version built on it, as mode asks.
func (capture *versionCapture) open(ctx context.Context, ranges versionRanges, mode storage.CaptureMode) error {
	if capture.lease.handle.ManifestSHA256 != capture.handle.ManifestSHA256 {
		return storage.ErrInventoryVersionChanged
	}
	if err := ranges.refusal(capture.lease.listing.Metadata()); err != nil {
		return err
	}

	ownOutput, err := capturedOwnOutput(capture.lease.listing.Metadata(), capture.source.root, capture.handle.Location, capture.path)
	if err != nil {
		return err
	}

	listed, err := capture.lease.listing.inventory()
	if err != nil {
		return err
	}
	capture.listed = listed

	capture.version = &rangePrepare{
		location:  capture.handle.Location,
		base:      strings.ToLower(capture.handle.ManifestSHA256),
		manifest:  capture.lease.listing.Metadata().Manifest.Manifest,
		limits:    capture.limits,
		volumeID:  capture.handle.VolumeID,
		unlock:    capture.unlockVersions,
		required:  mode != storage.CaptureWhole,
		ownOutput: ownOutput,
	}
	capture.version.allowUnread, capture.version.allowOtherDevice = recordedPlaces(mode, capture.source.kind == "local")
	capture.captured, err = ranges.arm(ctx, capture.path, listed, capture.version)
	return err
}

// errOwnOutputMoved declines a capture of a folder that holds a folder the
// listing left out as its own output, which is not this inventory's folder
// under the storage's root now, as when Varve's home moved: swath's walk
// would skip whatever is there now by its key.
var errOwnOutputMoved = errors.New("the listing's own output folder in the folder is not the inventory's folder now")

// capturedOwnOutput are the listing's own output folders (ownOutputFolders)
// that a refresh of path walks around: those at or under its folder. Each
// must be the inventory's folder, location, under root, as a managed
// listing's coverage verifies it (swathlist.CoverageExclusions); one that
// is not declines the capture (errOwnOutputMoved).
func capturedOwnOutput(metadata reader.Metadata, root, location, path string) ([]string, error) {
	key := directoryKey(path)
	var held []string
	for _, folder := range ownOutputFolders(metadata) {
		if strings.HasPrefix(folder, key) && folder != key {
			held = append(held, folder)
		}
	}
	if len(held) == 0 {
		return nil, nil
	}
	if unverified := swathlist.CoverageExclusions(held, held, root, location); len(unverified) > 0 {
		return nil, errOwnOutputMoved
	}
	return held, nil
}

// PrepareVersion prepares what the version the armed read was written
// into publishes (versionCapture.prepare). It answers nil for a read that
// is written into no version: none was armed, the read or its walk was not
// whole, or swath wrote no version of it (rangePrepare.walk): a walk that
// does not prove the range's content (refresh.ErrIncompleteWalk), or a
// listing the walk cannot reproduce (refresh.ErrIncompatibleDataset). A
// version that cannot be read as recorded is
// storage.ErrInventoryVersionChanged.
func (observer *versionObserver) PrepareVersion(ctx context.Context, read storage.PathRead, ancestors []storage.SavedAncestor) (*storage.InventoryVersionUpdate, error) {
	capture, count := observer.armed, observer.count
	observer.armed, observer.count = nil, nil
	if capture == nil {
		return nil, nil
	}
	defer capture.release()
	capture.count = count

	readCtx := ctx
	if capture.admitted != nil && capture.admitted != ctx {
		if capture.admitted.Err() != nil && ctx.Err() == nil {
			return nil, context.Cause(capture.admitted)
		}
		var cancel context.CancelCauseFunc
		readCtx, cancel = context.WithCancelCause(ctx)
		stop := context.AfterFunc(capture.admitted, func() {
			cancel(context.Cause(capture.admitted))
		})
		defer func() {
			stop()
			cancel(nil)
		}()
	}

	start := time.Now()
	prepared, err := capture.prepare(readCtx, read, ancestors, observer.versionRanges)
	observer.inventories.logVersion(ctx, prepared, capture.totalsSummed, time.Since(start))
	switch {
	case ctx.Err() != nil:
		return nil, context.Cause(ctx)
	case capture.admitted != nil && capture.admitted.Err() != nil:
		return nil, context.Cause(capture.admitted)
	case errors.Is(err, storage.ErrInventoryVersionChanged):
		return nil, err
	case err != nil && observer.client:
		if reason, declines := declinesPatch(err); declines {
			observer.declined = err
			observer.inventories.logPatchDeclined(ctx, reason)
			return nil, nil
		}
		return nil, clientPatchError(err)
	case err != nil:
		observer.declined = err
		return nil, nil
	}
	return prepared, nil
}

// prepare is the phases of one version, which swath wrote during the
// read's walk and no record names yet: the read is checked to be the whole
// read of the captured range, or one whose omissions the version records
// (rangePrepare.recordsLeftOut), and the figures are prepared for the
// transaction that makes the version current. A version left unpublished
// stays while the inventory does: its files are swath's, and another
// version may share them.
func (capture *versionCapture) prepare(ctx context.Context, read storage.PathRead, ancestors []storage.SavedAncestor, ranges versionRanges) (*storage.InventoryVersionUpdate, error) {
	if read.Path != capture.path || read.StorageID != capture.id {
		return nil, errReadNotWhole
	}
	if err := capture.captured.Err(); err != nil {
		// A walk swath refused is spent with the capture: swath's refusal,
		// when there is one, is why.
		return nil, errors.Join(err, capture.version.err)
	}
	version, err := capture.version.version()
	if err != nil {
		return nil, err
	}
	figures, err := capture.figures(ctx, read, ancestors, version, ranges)
	if err != nil {
		return nil, err
	}
	if figures.read.LeftOut && !capture.version.recordsLeftOut(figures.read, version) {
		return nil, errReadNotWhole
	}
	capture.totalsSummed = figures.totalsSummed
	return &storage.InventoryVersionUpdate{
		Expected:          storage.InventoryVersion{InventoryID: capture.inventory.ID, ManifestSHA256: capture.handle.ManifestSHA256},
		ManifestSHA256:    version.ManifestSHA256,
		PublishedAt:       version.PublishedAt,
		Totals:            figures.totals,
		Coverage:          figures.coverage,
		UnreadEntriesOnly: figures.unreadOnly,
		Read:              figures.read,
		Ancestors:         figures.ancestors,
		FoundBelow:        figures.foundBelow,
		ReplacedHolder:    capture.captured.Prefix() != ranges.key(read.Path),
		KeepsOthers:       figures.keepsOthers,
		Counted:           figures.counted,
	}, nil
}

// CountVersion asks the next version prepared to count the range it
// replaces (storage.VersionCounter).
func (observer *versionObserver) CountVersion(request storage.VersionCountRequest) {
	observer.count = &request
}

// release closes the capture's reader, gives back its lease and its
// admission, and lets go of the inventory's versions: swath writes nothing
// more there for it. Each runs, in that order, even when one before it
// panics.
func (capture *versionCapture) release() {
	defer capture.unlockVersions()
	defer capture.admission()
	defer capture.lease.release()
	if capture.listed != nil {
		_ = capture.listed.Close()
	}
}

// admissionFailure is a capture's failure to be admitted (Options.Admit),
// err, which is the capture's answer, never a decline.
type admissionFailure struct {
	err error
}

func (failure admissionFailure) Error() string {
	return failure.err.Error()
}

// unlockVersions lets go of the inventory's owner lock, once.
func (capture *versionCapture) unlockVersions() {
	if capture.versions != nil {
		_ = capture.versions.Close()
		capture.versions = nil
	}
}

// disarm drops a capture that was armed and never prepared, and the live
// observer's, even when the capture's release panics.
func (observer *versionObserver) disarm() {
	defer observer.versionRanges.disarm()
	if armed := observer.armed; armed != nil {
		observer.armed = nil
		armed.release()
	}
}

// Close releases what an armed capture holds, and closes the live
// observer when it holds something to close, even when the release
// panics.
func (observer *versionObserver) Close() (err error) {
	if closer, ok := observer.versionRanges.(interface{ Close() error }); ok {
		defer func() { err = closer.Close() }()
	}
	observer.disarm()
	return nil
}

var _ storage.RangeVersionWriter = (*versionObserver)(nil)

// recordedPlaces are the places a capture in mode of a source, local or
// not, asks swath to record in place of refusing its walk: with
// allowUnread every place the walk could not read, for a folder's capture
// that keeps what it read (storage.CaptureFolderWithGaps); with
// allowOtherDevice only nested mounts, which are no shortfall, for a
// folder's strict capture (storage.CaptureFolder). Only a Filesystem's
// walk meets either, and a registered folder's capture records neither.
func recordedPlaces(mode storage.CaptureMode, local bool) (allowUnread, allowOtherDevice bool) {
	return local && mode == storage.CaptureFolderWithGaps, local && mode == storage.CaptureFolder
}
