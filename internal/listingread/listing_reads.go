// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"log/slog"
	"os"

	"github.com/varveio/swath/reader"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// Options are what a composition sets on the listing reads it
// builds (New), once, before they serve; the zero value is a
// server's that reads its own record.
type Options struct {
	// RecordHome is the record's home. A live read of a Filesystem's path
	// patterns writes a temporary listing under os.TempDir, and refuses to
	// when that directory is inside RecordHome (temporaryInventoryBase);
	// "" checks nothing, and the listing is still written under
	// os.TempDir.
	RecordHome string
	// Logger receives one record per inventory-backed contents page; nil
	// is silent.
	Logger *slog.Logger
	// OpenLive opens a Bucket's live lister, without credentials when
	// anonymous, for every read that lists a Bucket live: browsing, usage
	// reports and refreshes (Resolver); nil opens it through swathsource.
	OpenLive func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error)
	// LocalOnly refuses an inventory kept in an object store, READ_ONLY,
	// before anything of it is read, on every path that reads one:
	// browsing, the Resolver's inventory reads and named listings, and
	// imports (Importer). It does not refuse a Bucket's live lister
	// (OpenLive).
	LocalOnly bool
	// Datasets say how an inventory opened for browsing is read; zero is
	// the reads' settings (recordedReads).
	Datasets DatasetReads
	// Usage bounds the reads of usage reports and of the sums of a level
	// sorted by size; nil is explore.UsageReadLimit and
	// explore.UsageFolderLimit.
	Usage *explore.UsageLimits
	// SortEntries is the most entries of a level that a sort by anything
	// but name orders; 0 is sortEntryLimit.
	SortEntries int64
}

// Reads is what services read storages through (storage.Readers.Figures,
// and explore.Readers.Buckets and Usages): inventories and a Bucket's children through the
// listing source, and what a storage holds now through the live reads.
type Reads struct {
	*listingSource
	*liveReads
}

// New builds the listing source over handles and the live reads with
// options, which share one settings value.
func New(handles storage.InventoryRepository, options Options) Reads {
	reads := Reads{listingSource: newListingSource(handles), liveReads: newLiveReads(options.RecordHome)}
	limits := &settings{localOnly: options.LocalOnly}
	reads.listingSource.limits, reads.liveReads.limits = limits, limits
	if options.OpenLive != nil {
		reads.listingSource.openLive, reads.liveReads.openLive = options.OpenLive, options.OpenLive
	}
	reads.listingSource.usage = options.Usage
	if options.SortEntries != 0 {
		reads.listingSource.sortEntries = options.SortEntries
	}
	if browser := reads.listingSource.inventories; browser != nil {
		browser.limits = limits
		browser.logger = options.Logger
		browser.reads = options.Datasets
	}
	return reads
}

// settings are what the reads share (New); zero Reads share none, the
// default.
func (reads Reads) settings() *settings {
	if reads.listingSource == nil {
		return nil
	}
	return reads.listingSource.limits
}

// Resolver is the refresh resolver of a server of version over the reads'
// inventories, with their settings and their live lister (Options): it
// reads a Filesystem, a Bucket and an inventory.
func (reads Reads) Resolver(version string) storage.RefreshResolver {
	return newRefreshObserverResolver(version, reads.listingSource.inventories, resolverOptions{limits: reads.settings(), openLive: reads.listingSource.openLive})
}

// Importer reads a finished listing for an import or a settlement, with
// the reads' settings.
func (reads Reads) Importer() storage.ListingReader {
	return importListings{limits: reads.settings()}
}

// ReadFolderListing reads the listing in the folder that open opens, of
// binding, as Importer reads an import's, but as a listing Varve made
// itself in that folder, on this machine, with the reads' bounds.
// beginImport, when not nil, is called once the listing is open and before
// it is read. A folder or a listing that cannot be opened is
// unopenedListing's error (readFolderListing).
func (reads Reads) ReadFolderListing(ctx context.Context, binding storage.RefreshBinding, open func() (*os.Root, error), beginImport func(), volumeID *storage.VolumeID) (storage.ImportedListing, error) {
	return readFolderListing(ctx, binding, open, beginImport, volumeID, reads.settings())
}

// OpenFolderVersion opens the managed inventory in folder at the version
// whose manifest hashes to digest (openFolderVersion), with the reads'
// bounds of a recorded dataset opened again.
func (reads Reads) OpenFolderVersion(ctx context.Context, folder *ImportFolder, digest string) (*reader.Dataset, error) {
	return openFolderVersion(ctx, folder, digest, reads.settings().recordedReads().Limits)
}
