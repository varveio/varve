// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/storage"
)

// errManifestMissing reports that the version the record names has no
// manifest in the inventory's folder. A reader that read the digest before
// the record moved it, and the old version's file was then removed, reads
// the record again (inventoryBrowser.acquire).
var errManifestMissing = errors.New("the manifest of the recorded version does not exist")

// openRecordedDataset opens the dataset handle names at the version the
// handle records, as openDataset opens one, keeping a remote dataset's
// bytes in cache, which may be nil, and refuses a manifest that is not
// that version. A managed inventory on this machine is opened at that
// version (openFolderVersion), whose manifest swath's reader opens by its
// SHA-256; any other at its manifest.json, the only version it has, whose
// SHA-256 is checked against the handle's here.
func openRecordedDataset(ctx context.Context, handle storage.InventoryHandleRecord, cache *objfile.ByteCache) (*swathListing, error) {
	return openRecordedDatasetWith(ctx, handle, cache, recordedReads())
}

// openRecordedDatasetWith is openRecordedDataset read as reads says.
func openRecordedDatasetWith(ctx context.Context, handle storage.InventoryHandleRecord, cache *objfile.ByteCache, reads datasetReads) (*swathListing, error) {
	if remoteLocation(handle.Location) || !handle.Managed {
		return openRecordedManifest(ctx, handle, cache, reads)
	}

	folder, err := openImportFolder(ctx, handle.Location)
	if err != nil {
		return nil, missingDataset(err)
	}
	dataset, err := openFolderVersion(ctx, folder, handle.ManifestSHA256, reads.limits)
	if err != nil {
		return nil, errors.Join(err, folder.Close())
	}
	return &swathListing{dataset: dataset, folder: folder}, nil
}

// openRecordedManifest opens an external or remote dataset at its one
// manifest (openDataset) and refuses it when that manifest is not the one
// handle records.
func openRecordedManifest(ctx context.Context, handle storage.InventoryHandleRecord, cache *objfile.ByteCache, reads datasetReads) (*swathListing, error) {
	listing, err := openDatasetWith(ctx, handle.Location, handle.Snapshot, cache, reads)
	if err != nil {
		return nil, err
	}
	if digest := manifestSHA256(listing.dataset.Metadata()); !strings.EqualFold(digest, handle.ManifestSHA256) {
		return nil, errors.Join(refuseManifestMismatch(digest, handle.ManifestSHA256), listing.Close())
	}
	return listing, nil
}

// openFolderVersion opens the managed inventory in folder at the version
// whose manifest hashes to digest, as swath's reader resolves it
// (reader.OpenSnapshot), with the reader's limits. A version whose manifest does not exist is
// errManifestMissing, refused as not the recorded dataset
// (errManifestMismatch) when the listing's manifest.json is another
// version; a manifest that is not that version is refused so too.
func openFolderVersion(ctx context.Context, folder *importFolder, digest string, limits seekparquet.Limits) (*reader.Dataset, error) {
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
func hasManifest(ctx context.Context, folder *importFolder) bool {
	file, err := folder.Open(ctx, seekparquet.ManifestName)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}
