// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// RangeVersionWriter is a live observer of a Filesystem or a Bucket that
// can write what one read of a folder, or of a key prefix, found into the
// storage's inventory in use, as a new version of that inventory
// (InventoryVersionUpdate). The refresher arms it before the read and
// asks it for the version after.
type RangeVersionWriter interface {
	// CaptureRange arms the observer's next read, of path, to keep what
	// its walk reads, for a version of inventory, the inventory in use as
	// the record holds it now, as mode asks. It reports false, and arms
	// nothing, when the inventory cannot take a version written here. An
	// inventory whose recorded version is gone is
	// ErrInventoryVersionChanged.
	CaptureRange(ctx context.Context, id extid.StorageID, path string, inventory InventoryInUse, mode CaptureMode) (bool, error)

	// PrepareVersion prepares what the version in which read, the armed
	// read as it ended, replaces what the inventory lists at its path
	// publishes: the read, an observation for each of ancestors, and the
	// inventory's totals. The version's files are written and no record
	// names it yet; one left unpublished stays, named by nothing, until the
	// inventory is removed. It answers nil when the read is not written
	// into the inventory, as one that left something out is not unless
	// CaptureFolderWithGaps armed it and the version records where; the
	// read then publishes as any live read.
	PrepareVersion(ctx context.Context, read PathRead, ancestors []SavedAncestor) (*InventoryVersionUpdate, error)
}

// CaptureMode is what a refresh asks of the capture of its read
// (RangeVersionWriter.CaptureRange).
type CaptureMode int

const (
	// CaptureWhole writes the read into a version only when it read its
	// range whole, and may capture the folder holding the path. A read
	// that cannot be captured is made plainly.
	CaptureWhole CaptureMode = iota

	// CaptureFolder takes only the addressed folder or prefix, and never
	// falls back to a second live read: the refresh of a folder that is
	// not registered, which writes its read into a version or publishes
	// nothing. A Filesystem's version records each nested mount the walk
	// listed and did not enter, and swath refuses, before it writes
	// anything, a walk that went on past any other place it could not
	// read.
	CaptureFolder

	// CaptureFolderWithGaps is CaptureFolder, and also writes a read of a
	// Filesystem's folder that went on past places it could not read, and
	// located each, into a version that records those places
	// (refreshPath-unregistered-folder.md, "Publish a read that left
	// something out"). Varve reads such a version knowing where its gaps
	// lie. The version also records each nested mount the walk met and did
	// not enter among its places, which is no shortfall.
	CaptureFolderWithGaps
)

// SavedAncestor is a registered path above the path read, with the
// observation its row holds, nil for none.
type SavedAncestor struct {
	Path        string
	Observation *ObservationRecord
}

// rangeVersion is the writer of one live refresh that may write its read
// into the inventory in use, or nil when the refresh cannot: a request
// under a limit, whose read may stop early, or an observer that writes no
// version.
func (service *Refresher) rangeVersion(request PathRefreshRequest, observer observation.MultiSource) RangeVersionWriter {
	if request.MaxDuration != nil || request.MaxEntries != nil {
		return nil
	}
	writer, _ := observer.(RangeVersionWriter)
	return writer
}

// captureRange arms writer, when the refresh has one, for the next read
// of path when the storage's inventory in use can take a version written
// here (versionable), and reports whether it did. Whether that inventory's
// listing takes this version is the writer's to say.
func (service *Refresher) captureRange(ctx context.Context, id extid.StorageID, path string, writer RangeVersionWriter) (bool, error) {
	if writer == nil {
		return false, nil
	}
	inUse, ok, err := service.repository.InventoryInUse(ctx, id)
	if err != nil || !versionable(inUse, ok) {
		return false, err
	}
	return writer.CaptureRange(ctx, id, path, inUse, CaptureWhole)
}

// prepareVersion asks writer for the version read is written into, with
// the registered paths above the read as their rows are now.
func (service *Refresher) prepareVersion(ctx context.Context, writer RangeVersionWriter, read PathRead) (*InventoryVersionUpdate, error) {
	var ancestors []SavedAncestor
	for _, path := range PathAndAbove(read.StorageID, read.Path)[1:] {
		row, err := service.repository.GetRegisteredPath(ctx, read.StorageID.Owner(), path)
		if errors.Is(err, ErrPathRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		ancestors = append(ancestors, SavedAncestor{Path: path, Observation: row.Observation})
	}

	var count *versionCount
	if counter, counts := writer.(VersionCounter); counts && read.StorageID.Type == extid.Bucket {
		var err error
		if count, err = service.versionCount(ctx, read.StorageID); err != nil {
			return nil, err
		}
		if count != nil {
			counter.CountVersion(count.request)
		}
	}
	version, err := writer.PrepareVersion(ctx, read, ancestors)
	if err == nil && version != nil && count != nil {
		// What a count would refuse leaves the figures to be cleared.
		version.Figures, _ = count.figures(ctx, version.Counted, version.ManifestSHA256)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
	}
	if err != nil || version == nil || !version.ReplacedHolder {
		return version, err
	}
	beside, err := service.registeredBeside(ctx, read)
	if err != nil || beside {
		return nil, err
	}
	return version, nil
}

// registeredBeside reports whether a path is registered in the folder that
// holds read.Path other than that folder and read.Path with what is under
// it. A version that replaced that folder's keys (ReplacedHolder) would
// give such a path a row its figure does not have, so the read is written
// into no version and publishes its figures alone.
func (service *Refresher) registeredBeside(ctx context.Context, read PathRead) (bool, error) {
	holder := PathAndAbove(read.StorageID, read.Path)[1]
	rows, err := service.repository.RegisteredPathsUnder(ctx, read.StorageID, holder)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.Path != holder && !AtOrUnder(read.StorageID, read.Path, row.Path) {
			return true, nil
		}
	}
	return false, nil
}

// RangeCaptureMode is how a read of a storage of kind is captured. Of a path
// not registered, only a Filesystem's without requireFull keeps what its walk
// read past places it could not read.
func RangeCaptureMode(kind extid.Type, registered, requireFull bool) CaptureMode {
	switch {
	case registered:
		return CaptureWhole
	case requireFull || kind != extid.Filesystem:
		return CaptureFolder
	}
	return CaptureFolderWithGaps
}

// versionable reports whether inUse, the storage's inventory in use when ok,
// can take a version written here (Inventory.refreshable). A report cannot: its
// figures and those of a live read are not current through the same time.
func versionable(inUse InventoryInUse, ok bool) bool {
	handle := inUse.Handle
	return ok && inUse.Completed && handle != nil && (handle.Managed || handle.Received) &&
		handle.ScopePrefix == "" && !inUse.FromReport && handle.InventoryID != nil && *handle.InventoryID == inUse.ID
}

// publishVersion publishes a prepared version. The answer is a live
// read's: the folder was read from storage, and no inventory was.
func (service *Refresher) publishVersion(ctx context.Context, version *InventoryVersionUpdate) (PathRefreshResult, error) {
	return service.repository.PublishInventoryVersion(ctx, version.Read.StorageID, *version)
}
