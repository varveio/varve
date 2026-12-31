// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"os"
	"strings"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// receivedLimits bounds what a received listing (commitInventory), which a
// client sent and the server keeps, may make the reader use. They hold at the
// commit's check and at every later opening. A client must not be able to make
// the server hold more than a few hundred MiB for a listing.
//
// They admit every listing of a disk that swath writes within a drop-off's
// limit. Such a listing has at most reader.MaxParts parts, pages of 1,024 rows
// whose keys take at most 4 MiB, and row groups of about 8 MiB. A host's lower
// limits apply as well (receivedLimitsWithin). An external or a managed listing
// is read with the host's limits alone.
func receivedLimits() seekparquet.Limits {
	return seekparquet.Limits{
		ManifestBytes:        swathlist.MaxReceivedManifestBytes,
		Parts:                reader.MaxParts,
		FooterBytes:          4 << 20,
		PageIndexBytes:       4 << 20,
		MetadataMemory:       64 << 20,
		PageBytes:            16 << 20,
		PageValues:           1 << 20,
		PageMemory:           64 << 20,
		IndexMemory:          128 << 20,
		OffsetIndexMemory:    64 << 20,
		PageIndexCacheMemory: 32 << 20,
	}
}

const receivedWalkWorkers = 2

// receivedLimitsWithin are receivedLimits, each no higher than the same limit
// of host where host sets it.
func receivedLimitsWithin(host seekparquet.Limits) seekparquet.Limits {
	limits := receivedLimits()
	lower := func(limit *int64, bound int64) {
		if bound != 0 && bound < *limit {
			*limit = bound
		}
	}
	lower(&limits.ManifestBytes, host.ManifestBytes)
	if host.Parts != 0 && host.Parts < limits.Parts {
		limits.Parts = host.Parts
	}
	lower(&limits.FooterBytes, host.FooterBytes)
	lower(&limits.PageIndexBytes, host.PageIndexBytes)
	lower(&limits.MetadataMemory, host.MetadataMemory)
	lower(&limits.PageBytes, host.PageBytes)
	lower(&limits.PageValues, host.PageValues)
	lower(&limits.PageMemory, host.PageMemory)
	lower(&limits.IndexMemory, host.IndexMemory)
	lower(&limits.OffsetIndexMemory, host.OffsetIndexMemory)
	lower(&limits.PageIndexCacheMemory, host.PageIndexCacheMemory)
	limits.GetRows = host.GetRows
	return limits
}

// openReceivedListing opens the received listing in root within
// receivedLimitsWithin host. Its walks are bounded to receivedWalkWorkers. A
// manifest that names files no server copies (copyable) is not one Varve takes.
// release closes the listing and root.
func openReceivedListing(ctx context.Context, root *os.Root, host seekparquet.Limits) (*swathListing, func(), error) {
	opened, release, err := openFolderManifest(ctx, newImportFolder(root), seekparquet.OpenOptions{ManifestPath: seekparquet.ManifestName, Limits: receivedLimitsWithin(host)})
	if err != nil {
		return nil, nil, err
	}
	opened.walkWorkers = receivedWalkWorkers
	if opened.dataset != nil && !copyable(opened.dataset.SeekParquet().Metadata().Files()) {
		dataset := opened.dataset
		opened.dataset = nil
		if err := dataset.Close(); err != nil {
			release()
			return nil, nil, err
		}
	}
	return opened, release, nil
}

// openReceivedRemoteListing opens a received listing at a remote object-store
// prefix within receivedLimitsWithin host, applying receivedWalkWorkers and
// copyable part-path checks matching openReceivedListing.
func openReceivedRemoteListing(ctx context.Context, location string, host seekparquet.Limits, openRemote RemoteOpener) (*swathListing, func(), error) {
	opened, err := openRemoteManifest(ctx, location, importOptions(receivedLimitsWithin(host)), openRemote, true)
	if err != nil {
		return nil, nil, err
	}
	release := func() { _ = opened.Close() }
	opened.walkWorkers = receivedWalkWorkers
	if opened.dataset != nil && !copyable(opened.dataset.SeekParquet().Metadata().Files()) {
		dataset := opened.dataset
		opened.dataset = nil
		if err := dataset.Close(); err != nil {
			release()
			return nil, nil, err
		}
	}
	return opened, release, nil
}

func listedFiles(files []seekparquet.PartFile) []storage.ListedFile {
	listed := make([]storage.ListedFile, len(files))
	for i, file := range files {
		listed[i] = storage.ListedFile{Path: file.Path, Bytes: file.Bytes, SHA256: file.SHA256}
	}
	return listed
}

// copyable reports whether a listing's files can be copied
// (api/v1/spec/api/commitInventory-checks.md#a-manifest-the-server-takes). The
// names are judged by one rule on every system, so that no server refuses what
// another took. Paths that differ only by letter case are refused, since some
// disks take them for one file.
func copyable(files []seekparquet.PartFile) bool {
	paths := map[string]bool{seekparquet.ManifestName: true}
	for _, file := range files {
		// Lowering what was raised joins the letters that have two small forms.
		folded := strings.ToLower(strings.ToUpper(file.Path))
		if file.SHA256 == "" || paths[folded] || dropoff.CheckName(file.Path) != nil {
			return false
		}
		paths[folded] = true
	}
	return true
}
