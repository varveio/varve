// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// errManifestMissing reports that the version the record names has no
// manifest in the inventory's folder. A reader that read the digest before
// the record moved it, and the old version's file was then removed, reads
// the record again (inventoryBrowser.acquire).
var errManifestMissing = errors.New("the manifest of the recorded version does not exist")

// openRecordedDataset opens the dataset handle names at the version the
// handle records, as openDataset opens one, keeping a remote dataset's
// bytes in cache, which may be nil, and refuses a manifest that is not
// that version. A managed or received inventory on this machine is opened at
// that version (OpenFolderVersion), and a received one within receivedLimits
// too. Any other is opened at its manifest.json, the only version it has. It
// opens nothing that reads refuse.
func openRecordedDataset(ctx context.Context, handle storage.InventoryHandleRecord, cache *objfile.ByteCache, reads DatasetReads) (*swathListing, error) {
	if err := reads.check(ctx, handle.Location); err != nil {
		return nil, err
	}
	if RemoteLocation(handle.Location) || !handle.Managed && !handle.Received {
		return openRecordedManifest(ctx, handle, cache, reads)
	}

	limits, workers := reads.Limits, 0
	if handle.Received {
		limits, workers = receivedLimitsWithin(reads.Limits), receivedWalkWorkers
	}
	folder, err := openRecordedFolder(ctx, handle.Location, reads)
	if err != nil {
		return nil, missingDataset(err)
	}
	dataset, err := openFolderVersion(ctx, folder, handle.ManifestSHA256, limits)
	if err != nil {
		return nil, errors.Join(err, folder.Close())
	}
	return &swathListing{dataset: dataset, folder: folder, walkWorkers: workers}, nil
}

// openRecordedFolder opens the folder at location of a managed or received
// inventory, through the home folder reads hold when they hold one.
func openRecordedFolder(ctx context.Context, location string, reads DatasetReads) (*ImportFolder, error) {
	if reads.listingHomeFolder == nil || reads.listingHome == "" {
		return OpenImportFolder(ctx, location)
	}
	rel, ok := relativeUnderHome(reads.listingHome, location)
	if !ok {
		return nil, fs.ErrInvalid
	}
	root, err := swathlist.OpenFolderIn(reads.listingHomeFolder, rel)
	if err != nil {
		return nil, err
	}
	return ImportFolderOf(root), nil
}

// findRecordedVersion reports whether the version handle records, opened
// with metadata, is still in the folder of its managed or received
// inventory: its manifest is opened and not read. Varve writes such a
// listing once, in a folder of its own, and a refresh adds a version beside
// the others, so a manifest that is there is the one that was opened. One
// that is not is errManifestMissing, as openFolderVersion's is.
func findRecordedVersion(ctx context.Context, handle storage.InventoryHandleRecord, metadata reader.Metadata, reads DatasetReads) error {
	folder, err := openRecordedFolder(ctx, handle.Location, reads)
	if err != nil {
		return missingDataset(err)
	}
	defer folder.Close()

	name := seekparquet.ManifestName
	if metadata.InitialManifestSHA256 != nil {
		name = seekparquet.SnapshotPath(strings.ToLower(handle.ManifestSHA256))
	}
	manifest, err := folder.Open(ctx, name)
	switch {
	case err == nil:
		return manifest.Close()
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("%w: %w", errManifestPermission, err)
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %w", errManifestMissing, missingDataset(err))
	}
	return err
}

// relativeUnderHome returns the clean slash-separated path of location below
// home when location is strictly inside home.
func relativeUnderHome(home, location string) (string, bool) {
	if home == "" || location == "" {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(home), filepath.Clean(location))
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// openRecordedManifest opens an external or remote dataset at its one
// manifest (openDataset) and refuses it when that manifest is not the one
// handle records.
func openRecordedManifest(ctx context.Context, handle storage.InventoryHandleRecord, cache *objfile.ByteCache, reads DatasetReads) (*swathListing, error) {
	listing, err := openDataset(ctx, handle.Location, handle.Snapshot, cache, reads)
	if err != nil {
		return nil, err
	}
	if digest := ManifestSHA256(listing.Metadata()); !strings.EqualFold(digest, handle.ManifestSHA256) {
		return nil, errors.Join(refuseManifestMismatch(digest, handle.ManifestSHA256), listing.Close())
	}
	return listing, nil
}

// openFolderVersion opens the managed or received inventory in folder at the
// version whose manifest hashes to digest, within limits. A version whose
// manifest does not exist is errManifestMissing. It is refused as not the
// recorded dataset
// (errManifestMismatch) when the listing's manifest.json is another
// version; a manifest that is not that version is refused so too.
func openFolderVersion(ctx context.Context, folder *ImportFolder, digest string, limits seekparquet.Limits) (*reader.Dataset, error) {
	dataset, err := reader.OpenSnapshot(ctx, folder, strings.ToLower(digest), seekparquet.OpenOptions{Limits: limits})
	var semantic *reader.SemanticError
	switch {
	case err == nil:
		return dataset, nil
	case errors.Is(err, fs.ErrPermission):
		return nil, fmt.Errorf("%w: %w", errManifestPermission, err)
	case errors.Is(err, seekparquet.ErrInvalidRequest):
		return nil, errInvalidBrowseInventory
	case errors.Is(err, fs.ErrNotExist) && hasManifest(ctx, folder):
		return nil, fmt.Errorf("%w: %w", errManifestMissing, refuseInventory("%w: %v", errManifestMismatch, err))
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("%w: %w", errManifestMissing, missingDataset(err))
	case errors.As(err, &semantic) && semantic.Kind == reader.KindMetadata:
		return nil, refuseInventory("%w: %v", errManifestMismatch, err)
	case seekparquet.RefusalCodeOf(err) == seekparquet.CodeManifestMismatch:
		return nil, refuseInventory("%w: %v", errManifestMismatch, err)
	}
	return nil, missingDataset(err)
}

// hasManifest reports whether folder holds a dataset's manifest.json.
func hasManifest(ctx context.Context, folder *ImportFolder) bool {
	file, err := folder.Open(ctx, seekparquet.ManifestName)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}
