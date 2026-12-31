// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"log/slog"
	"os"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// Options are what a composition sets on the listing reads it
// builds (New), once, before they serve; the zero value is a
// server's that reads its own record.
//
// Four reads of a saved listing are outside Datasets: Swath's range
// writer (refresh.Prepare), its move of CURRENT (refresh.SetCurrent, in
// service) and its removal of an inventory's versions (refresh.PruneIn and
// refresh.ClearCurrentIn, in swathlist) read with the reader's default
// limits, since they take none. The range writer reads a received listing so
// too, outside receivedLimits. The other three reach managed listings alone.
// Only the range writer is admitted, inside its capture's admission (Admit). A
// runner's ReachedEnd reads only the manifest's JSON, at most 64 MiB, and is
// not admitted.
type Options struct {
	// RecordHome is the record's home. A live read of a Filesystem's path
	// patterns writes a temporary listing under os.TempDir, and refuses to
	// when that directory is inside RecordHome (temporaryInventoryBase);
	// "" checks nothing, and the listing is still written under
	// os.TempDir.
	RecordHome string
	// ListingHome and ListingHomeFolder, when both are set, anchor reads and
	// version locks of managed and received inventories under ListingHome to
	// the already-open folder ListingHomeFolder without reopening ListingHome
	// by path. ListingHomeFolder must support OpenRoot (localfs.OpenFolder,
	// localfs.OpenUnlinkedFolder, or localfs.FolderOf). The caller owns
	// ListingHomeFolder, must keep it open until after Reads.Close returns,
	// and is responsible for closing it.
	//
	// Swath's range-version writer (refresh.Prepare and refresh.ApplyPatch)
	// still opens DatasetDir by string path.
	ListingHome       string
	ListingHomeFolder *localfs.Folder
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
	// CheckRemote, when not nil, is asked with its location before anything is
	// read of a recorded inventory kept in an object store. Its error refuses
	// the read. A *storage.ClientBucketError is INVENTORY_NOT_USABLE with that
	// cause (storage.Service.CheckListingRead). An import does not ask it: its
	// caller checks the location first.
	CheckRemote func(ctx context.Context, location string) error
	// OpenRemote, when not nil, opens a remote dataset root through a
	// caller-supplied ObjectSource instead of the default provider credentials.
	// Returning (nil, nil) falls back to the default provider opener. For
	// external locations during an unsigned read (storage.UnsignedInventoryRead),
	// OpenRemote is bypassed so anonymous reads never use provider credentials.
	OpenRemote RemoteOpener
	// Datasets say how the listings the reads open are read: an inventory
	// browsed, counted into figures or groups, refreshed from or updated
	// over a range, an import, a received listing (within receivedLimits
	// as well), a settlement, and a runner's measure of its inventories
	// (Reads.DatasetLimits). A zero field of its Limits is the
	// reader's default; an import keeps no more key indexes than
	// importIndexCeiling, and a read of a recorded listing no more than
	// recordedIndexCeiling, a lower IndexMemory than that applying. The
	// reads of a saved listing outside it are listed above.
	Datasets DatasetReads
	// Usage bounds the reads of usage reports and of the sums of a level
	// sorted by size; nil is explore.UsageReadLimit and
	// explore.UsageFolderLimit.
	Usage *explore.UsageLimits
	// SortEntries is the most entries of a level that a sort by anything
	// but name orders; 0 is sortEntryLimit.
	SortEntries int64
	// CursorSecret, at least storage.MinCursorSecret random bytes, is what
	// the key that signs the reads' children cursors is derived from, and
	// it is used for nothing else here: reads built with one secret take
	// each other's cursors, so a program that builds its reads again, or
	// more than one of them, keeps a client's cursors valid while the
	// inventory is unchanged. It may be the secret given to storage.New,
	// whose keys are derived under other labels, and to explore.New. Nil
	// draws a key at random for each New, and a cursor then outlives none;
	// New panics on a shorter secret.
	CursorSecret []byte
	// Admit, when not nil, is called for the reads of a saved listing that
	// these reads make, with the read's context and before the read opens
	// anything; the reads outside it are listed above. AdmitRead blocks until
	// the read may start, and returns the context the read runs under (which
	// may end at the server's limit of a read) and the release, called once
	// when the read is over. When ctx ends first, it returns the cause
	// (context.Cause). An error while ctx is live is an internal failure:
	// the read fails with a fixed message, and only Admit can report its own
	// error. It must not make a read wait for another of the same request
	// that is still admitted. Nil admits every read at once. Which reads
	// ask, and what they hold:
	// docs/internals/packages.md#reads-that-wait-for-admission.
	Admit storage.Admission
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
	if options.CursorSecret != nil {
		reads.listingSource.cursorKey, reads.listingSource.cursorErr = derivedCursorKey(options.CursorSecret), nil
	}
	openRemote := options.OpenRemote
	if openRemote == nil {
		openRemote = options.Datasets.OpenRemote
	}
	limits := &settings{
		localOnly:         options.LocalOnly,
		checkRemote:       options.CheckRemote,
		openRemote:        openRemote,
		datasets:          options.Datasets.Limits,
		admission:         options.Admit,
		listingHome:       options.ListingHome,
		listingHomeFolder: options.ListingHomeFolder,
	}
	reads.listingSource.limits, reads.liveReads.limits = limits, limits
	if options.OpenLive != nil {
		reads.listingSource.openLive, reads.liveReads.openLive = options.OpenLive, options.OpenLive
	}
	if options.Usage != nil {
		copied := *options.Usage
		reads.listingSource.usage = &copied
	}
	if options.SortEntries != 0 {
		reads.listingSource.sortEntries = options.SortEntries
	}
	if browser := reads.listingSource.inventories; browser != nil {
		browser.limits = limits
		browser.logger = options.Logger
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

// DatasetLimits are the reader's limits of a listing the reads open again
// (Options.Datasets), for a listing their host opens itself.
func (reads Reads) DatasetLimits() seekparquet.Limits {
	return reads.settings().recordedReads().Limits
}

// Admit admits a read of a saved listing that the reads' host makes
// itself, as the reads admit their own (Options.Admit): it returns the
// context the read runs under and the func that gives its turn back.
func (reads Reads) Admit(ctx context.Context) (context.Context, func(), error) {
	return reads.settings().admit(ctx)
}

// OpenFolderVersion opens the managed inventory in folder at the version
// whose manifest hashes to digest (openFolderVersion), with the reads'
// bounds of a recorded dataset opened again.
func (reads Reads) OpenFolderVersion(ctx context.Context, folder *ImportFolder, digest string) (*reader.Dataset, error) {
	return openFolderVersion(ctx, folder, digest, reads.settings().recordedReads().Limits)
}

// ReadReceived reads the received listing in the folder that open opens. It
// reads as Importer reads a folder on this machine, within receivedLimits. For
// a listing that a client made of its own machine, binding is the storage's on
// another machine. Nothing the listing names is then looked up on the server's
// disk.
func (reads Reads) ReadReceived(ctx context.Context, open func() (*os.Root, error), binding storage.RefreshBinding, check storage.ManifestCheck) (storage.ImportedListing, error) {
	return importListings{limits: reads.settings(), received: true}.readReceived(ctx, open, binding, check)
}

// ReadReceivedRemote reads a received listing kept at a remote object-store
// prefix, applying receivedLimits, copyable part checks, and Options.OpenRemote.
func (reads Reads) ReadReceivedRemote(ctx context.Context, location string, binding storage.RefreshBinding, check storage.ManifestCheck) (storage.ImportedListing, error) {
	return importListings{limits: reads.settings(), received: true}.readReceivedRemote(ctx, location, binding, check)
}
