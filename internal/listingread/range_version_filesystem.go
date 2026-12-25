// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"

	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// filesystemRanges is a Filesystem's live observer as a version of its
// inventory in use asks it (versionRanges): a range is a folder, which
// swath replaces with the directories above it restated
// (refresh.Prepare), and its rows are measured by du's rules, which know
// hard links, devices and mounts (localfs.ObserveInventory).
type filesystemRanges struct {
	*localfs.BoundSource
	binding storage.RefreshBinding
	version string
}

// refusal is filesystemRefreshRefusal: a listing kept to one filesystem
// that read each entry's stat.
func (ranges *filesystemRanges) refusal(metadata reader.Metadata) error {
	return filesystemRefreshRefusal(metadata)
}

// arm hands the walk of the folder the read captures (localfs.FolderCapture)
// to prepare. That is the folder at path, or the one holding it when the
// listing has a folder where the tree now has another kind of entry.
func (ranges *filesystemRanges) arm(ctx context.Context, path string, listed swathsource.Inventory, prepare *rangePrepare) (rangeCapture, error) {
	held, err := listsFolder(ctx, listed, path)
	if err != nil {
		return nil, err
	}
	capture := folderCapture(prepare, held)
	ranges.Capture(capture)
	return capture, nil
}

func (ranges *filesystemRanges) scopes(ctx context.Context, path string, listed swathsource.Inventory, prepare *rangePrepare) ([]string, bool, error) {
	held, err := listsFolder(ctx, listed, path)
	if err != nil {
		return nil, false, err
	}
	return localfs.FolderScopes(path, held, prepare.required), held, nil
}

func listsFolder(ctx context.Context, listed swathsource.Inventory, path string) (bool, error) {
	folder, err := listed.Lookup(ctx, []byte(path))
	if err != nil {
		return false, err
	}
	return folder.State == listing.LookupPresent && folder.Entry != nil && folder.Entry.Kind == listing.KindDir, nil
}

// folderCapture is the capture of the folder a read of a Filesystem walks,
// whose walk prepare writes. held says the listing holds a folder at the path.
func folderCapture(prepare *rangePrepare, held bool) *localfs.FolderCapture {
	capture := &localfs.FolderCapture{
		VolumeID:        prepare.volumeID,
		FolderOnly:      prepare.required,
		Strict:          prepare.allowOtherDevice,
		BaseListsFolder: held,
		LeftOut:         prepare.ownOutput,
	}
	// Swath's read leaves the listing's own output folder out, whether or
	// not it wrote a version of it; a plain walk, after swath declined the
	// read or for the observer to read the folder again (ErrWalkAgain),
	// reads that folder like any other, and no path there is left out by
	// design.
	capture.Walk = func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
		if prepare.beforeWalk != nil {
			prepare.beforeWalk()
		}
		summary, err := prepare.walk(ctx, live, request, emit)
		if prepare.plain || errors.Is(err, localfs.ErrWalkAgain) {
			capture.LeftOut = nil
		}
		return summary, err
	}
	return capture
}

// disarm drops the capture of the next read.
func (ranges *filesystemRanges) disarm() {
	ranges.Capture(nil)
}

// key is a registered folder's directory key, "a/b/", or "" for the root.
func (ranges *filesystemRanges) key(path string) string {
	return directoryKey(path)
}

// replaced tallies the keys the version replaced, as swath names them
// (replacedIn), in both versions, by du's rules, with the device of the
// listing's root for the guard on devices. The folder's key, prefix, is
// among them.
func (ranges *filesystemRanges) replaced(ctx context.Context, measure versionMeasure, _ string, keys []string) (hidden, patch replacedRows, err error) {
	replaced, err := replacedIn(measure.replaced, ownOutputFolders(measure.metadata))
	if err != nil {
		return replacedRows{}, replacedRows{}, err
	}
	before := ranges.listing(measure, measure.capture.listed, measure.capture.lease.listing.Metadata(), measure.capture.handle.UnreadEntriesOnly)
	after := ranges.listing(measure, measure.rows, measure.metadata, measure.unreadOnly)
	return tallyFilesystemReplacement(ctx, before, after, replaced, keys)
}

// tallyFilesystemReplacement tallies both ranges against the old root
// device. Only devices inferred from the two listings can prove that
// untouched mount boundaries still have the same meaning.
func tallyFilesystemReplacement(ctx context.Context, before, after localfs.Inventory, replaced replacedKeys, keys []string) (hidden, patch replacedRows, err error) {
	oldListedDevice, err := localfs.InventoryRootDevice(ctx, before.Lister)
	if err != nil {
		return replacedRows{}, replacedRows{}, err
	}
	newListedDevice, err := localfs.InventoryRootDevice(ctx, after.Lister)
	if err != nil {
		return replacedRows{}, replacedRows{}, err
	}
	rootDevice := oldListedDevice
	if rootDevice == nil && before.OpenRootDevice != nil {
		rootDevice = before.OpenRootDevice(ctx)
	}

	hidden, err = tallyReplaced(ctx, before.Lister, replaced, keys, rootDevice, before.MaxLinkedFiles)
	if err != nil {
		return replacedRows{}, replacedRows{}, err
	}
	patch, err = tallyReplaced(ctx, after.Lister, replaced, keys, rootDevice, after.MaxLinkedFiles)
	hidden.listedRootDevice, patch.listedRootDevice = oldListedDevice, newListedDevice
	return hidden, patch, err
}

// keepsOthers reports whether both versions show the same device for the
// listing's root (sameRootDevice), in a listing whose unread entries let
// figures be carried (unreadGaps.carriesFigures).
func (ranges *filesystemRanges) keepsOthers(ctx context.Context, measure versionMeasure) (bool, error) {
	if !measure.gaps.carriesFigures() {
		return false, nil
	}

	before := ranges.listing(measure, measure.capture.listed, measure.capture.lease.listing.Metadata(), measure.capture.handle.UnreadEntriesOnly)
	after := ranges.listing(measure, measure.rows, measure.metadata, measure.unreadOnly)
	return sameRootDevice(ctx, before, after)
}

// sameRootDevice reports whether before and after, two versions of a
// Filesystem's listing, list the same device for its root, without opening the live root.
// A measure of any path from a listing compares each directory's device
// with the root's, to stop where a live walk stops
// (localfs.Inventory.RootDevice), and a version states the directories
// above its folder again with the devices they have now: one that showed
// another device for the root would measure a folder it did not touch as
// one on another device.
func sameRootDevice(ctx context.Context, before, after localfs.Inventory) (bool, error) {
	was, err := localfs.InventoryRootDevice(ctx, before.Lister)
	if err != nil {
		return false, err
	}
	is, err := localfs.InventoryRootDevice(ctx, after.Lister)
	if err != nil {
		return false, err
	}
	return sameDevice(was, is), nil
}

// measured measures paths from the new version's rows in one walk of the
// highest, by the rules of a refresh from the inventory
// (localfs.ObserveInventory).
func (ranges *filesystemRanges) measured(ctx context.Context, measure versionMeasure, paths []string, read bool) ([]observation.TargetResult, error) {
	// The walk reads every row under the highest path once, so it bypasses
	// the byte cache, as a refresh from the inventory does.
	listed := ranges.listing(measure, measure.rows, measure.metadata, measure.unreadOnly)
	if read {
		listed.Gaps, listed.Read = inventoryGaps(measure.rows), true
	}
	return localfs.ObserveInventory(objfile.WithCacheMode(ctx, objfile.CacheBypass), listed, observation.Target{Path: paths[0]}, paths, ranges.version)
}

// listing is a version of the inventory, read through rows, as a refresh
// from it reads it. unreadOnly is
// storage.InventoryVersionUpdate.UnreadEntriesOnly.
func (ranges *filesystemRanges) listing(measure versionMeasure, rows swathsource.Lister, metadata reader.Metadata, unreadOnly *int64) localfs.Inventory {
	listed := withUnread(localfs.Inventory{
		Lister:             rows,
		RootAllocatedBytes: manifestRootAllocatedBytes(metadata),
		MaxLinkedFiles:     measure.capture.limits.linkedFileLimit(),
		UnreadEntriesOnly:  unreadOnly,
		ListedAt:           measure.readAt,
		OpenRootDevice:     rootDeviceOpener(ranges.binding, measure.capture.source.root),
	}, metadata, inventoryGaps(rows), unreadOnly != nil)
	if metadata.Coverage != nil {
		listed.Excluded = metadata.Coverage.Exclusions
	}
	return listed
}
