// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"syscall"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathrun"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

const importIndexCeiling = 256 << 20

// importListings reads the listing at a location for importInventory: a
// folder on this machine, read rooted at that folder (ImportFolder), or
// a key prefix in S3 or Cloud Storage, read with the provider's
// environment and pinned to the versions read. It writes nothing
// anywhere.
type importListings struct {
	// limits bound what an import reads and holds; nil is the default.
	limits *settings
}

// ReadListing reads the manifest, checks every part (checkParts), and
// walks every entry once to sum the listing's figures, so a value the
// reader refuses fails the import here and is never recorded. A whole
// Bucket listing in an object store is the exception: its figures are
// read from its manifest and footers (statedFigures), and no row is read
// but those its part checks read.
// A listing whose key indexes need more than the import keeps
// (indexLimit) is storage.ErrIndexLimit; every other failure but
// cancellation is storage.ErrNotAListing. Neither carries its cause: what
// a listing or a provider says never reaches an answer.
func (listings importListings) ReadListing(ctx context.Context, location string, binding storage.RefreshBinding) (storage.ImportedListing, error) {
	source, err := bindingInventorySource(binding)
	if err != nil {
		return storage.ImportedListing{}, err
	}

	if listings.limits != nil && listings.limits.localOnly && RemoteLocation(location) {
		return storage.ImportedListing{}, remoteRefusal(nil)
	}
	return admitted(ctx, listings.limits, func() (storage.ImportedListing, error) {
		limits := listings.limits.datasetLimits(listings.limits.importIndexLimit())
		opened, release, err := openImportListing(ctx, location, limits)
		if err != nil {
			return storage.ImportedListing{}, notAListing(ctx)
		}
		defer release()
		opened.partsLimits = limits
		return readOpenedListing(ctx, opened, source, "", binding.OnThisMachine(), nil, listings.limits.linkedFileLimit())
	})
}

// readFolderListing reads the listing in the folder that open opens, of
// binding, as ReadListing reads an import's, but as a listing Varve made
// itself in that folder, on this machine (readOpenedListing), holding back
// no more hard-linked files than limits say. beginImport, when not nil, is
// called once the listing is open and before it is read. A folder or a
// listing that cannot be opened is unopenedListing's error.
func readFolderListing(ctx context.Context, binding storage.RefreshBinding, open func() (*os.Root, error), beginImport func(), volumeID *storage.VolumeID, limits *settings) (storage.ImportedListing, error) {
	source, err := bindingInventorySource(binding)
	if err != nil {
		return storage.ImportedListing{}, err
	}
	return admitted(ctx, limits, func() (storage.ImportedListing, error) {
		return readOpenedFolder(ctx, source, open, beginImport, volumeID, limits)
	})
}

// readOpenedFolder is readFolderListing of source, admitted.
func readOpenedFolder(ctx context.Context, source inventorySource, open func() (*os.Root, error), beginImport func(), volumeID *storage.VolumeID, limits *settings) (storage.ImportedListing, error) {
	root, err := open()
	if err != nil {
		return storage.ImportedListing{}, unopenedListing(ctx, err)
	}

	listing, release, err := openFolderListingWith(ctx, newImportFolder(root), seekparquet.OpenOptions{Limits: limits.datasetLimits(0)})
	if err != nil {
		return storage.ImportedListing{}, unopenedListing(ctx, err)
	}
	defer release()
	if beginImport != nil {
		beginImport()
	}
	return readOpenedListing(ctx, listing, source, filepath.Clean(root.Name()), true, volumeID, limits.linkedFileLimit())
}

// readOpenedListing is ReadListing of the listing opened, of source. It is
// full only when it left nothing out (listingCoverage). A nonempty runFolder
// names the output folder of a listing made here.
func readOpenedListing(ctx context.Context, opened *swathListing, source inventorySource, runFolder string, onThisMachine bool, volumeID *storage.VolumeID, linkedFiles int) (storage.ImportedListing, error) {
	madeHere := runFolder != ""
	metadata := opened.dataset.Metadata()
	if !metadata.Swath {
		return storage.ImportedListing{}, notAListing(ctx)
	}
	if err := opened.checkParts(ctx); err != nil {
		return storage.ImportedListing{}, unreadPart(ctx, err, madeHere)
	}
	snapshot, err := opened.snapshot()
	if err != nil {
		return storage.ImportedListing{}, notAListing(ctx)
	}
	filesystem := source.kind == "local"
	var prefix []byte
	var fsScope filesystemImportScope
	if filesystem && !madeHere {
		fsScope = source.filesystemScope(metadata)
		if fsScope.folderRelative || !wholeScope(metadata.Scope) {
			fsScope, err = admitFilesystemImportScope(ctx, opened.dataset, source, onThisMachine)
			if err != nil {
				return storage.ImportedListing{}, unreadPart(ctx, err, madeHere)
			}
			prefix = scopeKey(metadata)
		}
	}
	if !filesystem && !madeHere {
		prefix = scopeKey(metadata)
	}
	var root string
	if filesystem && (madeHere || onThisMachine && source.acceptSource(metadata.Source) == nil) {
		root = source.root
	}
	var figures listingFigures
	stated := opened.objects != nil && !filesystem && metadata.SchemaID == source.schema && wholeScope(metadata.Scope) && len(metadata.RefreshedRanges) == 0
	if stated {
		var ok bool
		if figures, ok = statedFigures(metadata); !ok {
			return storage.ImportedListing{}, notAListing(ctx)
		}
	} else if filesystem && len(prefix) > 0 && fsScope.prefix != "" {
		// Reopen the admitted folder to establish its holding device for the tally.
		canonical, device, _ := placeImportFolder(ctx, source.root, fsScope.prefix)
		if device == nil || canonical != fsScope.prefix {
			return storage.ImportedListing{}, notAListing(ctx)
		}
		figures, err = walkPrefixFigures(ctx, opened.dataset, prefix, device, linkedFiles)
	} else {
		rootBlocks := manifestRootAllocatedBytes(metadata)
		if fsScope.folderRelative {
			// The listing's root is the folder, whose own directory every
			// reader of the folder counts as unmeasured.
			rootBlocks = nil
		}
		figures, err = walkFigures(ctx, opened.dataset, filesystem, prefix, root, rootBlocks, linkedFiles)
	}
	if err != nil {
		return storage.ImportedListing{}, unreadPart(ctx, err, madeHere)
	}

	// A prefix walk omits rows outside its range. Refuse a manifest that
	// committed any of those rows instead of publishing a partial receipt.
	if len(prefix) > 0 && figures.entries != committedRows(metadata) {
		return storage.ImportedListing{}, notAListing(ctx)
	}

	read := storage.ImportedListing{
		ManifestSHA256: ManifestSHA256(metadata),
		VolumeID:       volumeID,
		Snapshot:       snapshot,
		Whole:          wholeScope(metadata.Scope),
		FileCount:      figures.files,
		SizeBytes:      figures.size,
		AllocatedBytes: figures.allocated,
		LeftOut:        figures.leftOut,
	}
	read.OfStorage, read.StorageMatch = listsStorage(source, metadata)
	if filesystem && !madeHere && (fsScope.folderRelative || !read.Whole) {
		read.Whole = false
		read.OfStorage = fsScope.ofStorage
		read.ScopePrefix = fsScope.prefix
		read.NotOneFilesystem = fsScope.notOneFilesystem
	}
	if read.OfStorage && !madeHere && !filesystem {
		read.ScopePrefix = source.bucketScope(metadata)
	}
	if madeHere {
		// A listing Varve made itself is of the Bucket as recorded,
		// partition and endpoint included: it is not matched by name.
		read.StorageMatch = ""
	}
	if read.OfStorage && read.Whole && madeHere && filesystem {
		metadata = managedRunCoverage(metadata, source.root, runFolder)
	}
	if coverage := metadata.Coverage; coverage != nil {
		read.ListingStartedAt = recordableTime(coverage.ListingStartedAt)
		read.ListingFinishedAt = recordableTime(coverage.ListingFinishedAt)
		read.Full, read.UnreadEntriesOnly, err = versionListingCoverage(ctx, metadata, figures, source, madeHere, fsScope.prefix != "", volumeID)
		if err != nil {
			return storage.ImportedListing{}, unreadPart(ctx, err, madeHere)
		}
	}
	return read, nil
}

// managedRunCoverage omits the verified output folder for coverage
// calculations. The original metadata still names all excluded paths.
func managedRunCoverage(metadata reader.Metadata, root, folder string) reader.Metadata {
	if metadata.Coverage != nil && len(metadata.Coverage.OwnOutputExclusions) > 0 {
		coverage := *metadata.Coverage
		coverage.Exclusions = swathlist.CoverageExclusions(coverage.Exclusions, coverage.OwnOutputExclusions, root, folder)
		metadata.Coverage = &coverage
	}
	return metadata
}

// unreadPart is the error of err, met reading a part of a listing: in a
// listing Varve made itself (madeHere), unopenedListing's; in an imported
// one, storage.ErrIndexLimit for a listing whose key indexes need more than
// the import keeps (indexLimit), else notAListing's. Neither answer
// carries the cause.
func unreadPart(ctx context.Context, err error, madeHere bool) error {
	switch {
	case madeHere:
		return unopenedListing(ctx, err)
	case ctx.Err() == nil && indexLimit(err):
		return storage.ErrIndexLimit
	}
	return notAListing(ctx)
}

// checkParts checks every part of the listing before an import reads it:
// a remote listing's by checkRemoteParts, whose checks keep the import's
// index allowance together (partsLimits), and which pins each part,
// and a local listing's in full (reader.Dataset.CheckSchema).
func (listing *swathListing) checkParts(ctx context.Context) error {
	if listing.objects != nil {
		limits := listing.partsLimits
		limits.IndexMemory = cmp.Or(limits.IndexMemory, importIndexCeiling)
		return checkRemoteParts(ctx, listing.dataset, listing.objects, limits)
	}
	return listing.dataset.CheckSchema(ctx)
}

// statedFigures are the figures of a whole Bucket listing in an object
// store, read from its manifest and its parts' footers instead of its
// rows. Each row is one object, and checkRemoteParts proved that each
// part's footer holds the rows its manifest entry commits, so the listing
// counts as many objects as it commits rows. Their lengths are left
// unread: the size is unknown and no object is counted unsized, which no
// sum of the lengths leaves (storage.InventoryResult.SizesSummed), until
// an inventory analysis sums them; the size of no object is 0. The
// figures are whole, and as
// complete as a walk would find them (statedComplete). ok is false when
// the parts commit no count of rows (committedRows).
func statedFigures(metadata reader.Metadata) (listingFigures, bool) {
	files := committedRows(metadata)
	if files < 0 {
		return listingFigures{}, false
	}
	return listingFigures{
		entries:  files,
		files:    files,
		size:     observation.Known(0, 0, files),
		whole:    true,
		complete: statedComplete(metadata.Coverage),
	}, true
}

// statedComplete is the walk's account (listing.WalkSummary.Complete) of a
// listing that holds no refreshed range, read from its coverage alone: it
// reached the end of its scope, read every entry, filtered and excluded
// nothing, and records no place it did not read. Where the walk would
// find otherwise, listingCoverage does not ask.
func statedComplete(coverage *reader.Coverage) bool {
	return coverage != nil && reachedScopeEnd(*coverage) && len(coverage.Filters) == 0 &&
		*coverage.Complete && *coverage.Unreadable == 0 && len(coverage.Unread) == 0 && !coverage.UnreadTruncated
}

// listingCoverage qualifies a completed listing only when both its manifest
// and the walk of its committed rows account for every shortfall.
func listingCoverage(ctx context.Context, coverage reader.Coverage, figures listingFigures, source inventorySource, madeHere bool, scopedFilesystem bool, volumeID *storage.VolumeID) (bool, *int64, error) {
	if !figures.whole || !reachedScopeEnd(coverage) {
		return false, nil, nil
	}
	filtered := len(coverage.Filters) != 0
	if filtered && !scopedFilesystem && (!madeHere || !source.acceptsFilters(coverage.Filters)) {
		return false, nil, nil
	}
	unread := *coverage.Unreadable
	if *coverage.Complete != (unread == 0) {
		return false, nil, nil
	}

	if filtered && !scopedFilesystem && volumeID != nil {
		_, liveID, err := openedRootVolume(ctx, source.root, true)
		if err != nil || storage.DifferentVolumeID(volumeID, liveID) {
			return false, nil, err
		}
	}

	if unread != 0 {
		return false, &unread, nil
	}
	return filtered || scopedFilesystem || figures.complete, nil, nil
}

// versionListingCoverage is listingCoverage of metadata, a version of a
// listing, with its partial ranges counted (versionCoverage). When the
// version's count of unread entries is not exact (listingUnread.counted)
// it is a lower bound: no figure may say they are the only reason, and
// how many, so the count is nil.
func versionListingCoverage(ctx context.Context, metadata reader.Metadata, figures listingFigures, source inventorySource, madeHere bool, scopedFilesystem bool, volumeID *storage.VolumeID) (bool, *int64, error) {
	full, unreadOnly, err := listingCoverage(ctx, *versionCoverage(metadata), figures, source, madeHere, scopedFilesystem, volumeID)
	if !versionUnread(metadata).counted {
		unreadOnly = nil
	}
	return full, unreadOnly, err
}

// openedRootDevice is the device of the directory at the absolute path
// root, opened one component at a time following no symbolic link, as a
// refresh opens a Filesystem's root; nil when it cannot be opened or its
// device is not known.
func openedRootDevice(ctx context.Context, root string) *uint64 {
	device, _, _ := openedRootVolume(ctx, root, false)
	return device
}

// rootVolumeProbe reads the two kinds of evidence available on an opened
// root. Tests can substitute the platform's device and volume observations.
var rootVolumeProbe = struct {
	device func(*os.File) (uint64, bool)
	id     func(context.Context, *os.File) (*storage.VolumeID, error)
}{
	device: openedDirectoryDevice,
	id: func(ctx context.Context, opened *os.File) (*storage.VolumeID, error) {
		var probe swathlocal.VolumeProbe
		return probe.ReadVolumeID(ctx, opened)
	},
}

// openedRootVolume reads the device and, when requested, the volume ID
// independently from one opened root. Each is nil when unknown.
func openedRootVolume(ctx context.Context, root string, probeID bool) (*uint64, *storage.VolumeID, error) {
	if root == "" {
		return nil, nil, nil
	}
	opened, err := localfs.OpenDirectory(ctx, root)
	if err != nil {
		return nil, nil, nil
	}
	defer func() { _ = opened.Close() }()

	var device *uint64
	if found, known := rootVolumeProbe.device(opened); known {
		device = &found
	}

	if !probeID {
		return device, nil, nil
	}

	volumeID, err := rootVolumeProbe.id(ctx, opened)
	return device, volumeID, err
}

// committedRows is the number of rows a listing's parts commit, each
// part's rows being its manifest entry's (a range of a file's rows, never
// the file's footer count), or -1 when a part commits a negative number or
// their sum does not fit an int64, which no walk hands on.
func committedRows(metadata reader.Metadata) int64 {
	var rows int64
	for _, part := range metadata.Manifest.Parts {
		if part.Rows < 0 || rows > math.MaxInt64-part.Rows {
			return -1
		}
		rows += part.Rows
	}
	return rows
}

// unopenedListing is the error of err, met opening the listing in an
// inventory's folder. A failure of the system to open a file there, too
// many open files, a permission denied or an I/O error, says nothing of
// the listing and is returned as it is, so that its settlement waits for
// a read that can open it. A folder or file that is absent, a link that
// loops or names too long a path, or a file where a folder should be is
// a listing no read will open, and is notAListing's.
func unopenedListing(ctx context.Context, err error) error {
	var errno syscall.Errno
	if !errors.As(err, &errno) || errors.Is(err, fs.ErrNotExist) || errno == syscall.ELOOP || errno == syscall.ENOTDIR || errno == syscall.ENAMETOOLONG {
		return notAListing(ctx)
	}
	return err
}

// notAListing is storage.ErrNotAListing, or the cancellation that stopped
// the read.
func notAListing(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return storage.ErrNotAListing
}

// listsStorage reports whether the manifest settles that the listing is of
// source, and how: its schema, kind and name, an Azure container's
// account, a Filesystem's root. An S3 manifest names the bucket and not
// the partition or endpoint whose bucket it is, so a listing of an S3
// bucket is of source by its provider and bucket name alone, which it
// reports as storage.InventoryMatchedByName (*A listing of an S3 bucket*
// in api/v1/spec/api/importInventory-checks.md). A listing of another
// provider or another name is of other storage (importInventory, other_storage).
func listsStorage(source inventorySource, metadata reader.Metadata) (bool, storage.InventoryStorageMatch) {
	if metadata.SchemaID != source.schema || source.acceptSource(metadata.Source) != nil {
		return false, ""
	}
	if source.schema == reader.S3ObjectsV1 {
		return true, storage.InventoryMatchedByName
	}
	return true, ""
}

// wholeScope reports whether a listing is of its whole source.
func wholeScope(scope *reader.Scope) bool {
	return scope != nil && scope.Kind != nil && *scope.Kind == "whole" && (scope.Prefix == nil || *scope.Prefix == "")
}

// reachedScopeEnd requires explicit end-of-scope and exclusion evidence.
func reachedScopeEnd(coverage reader.Coverage) bool {
	return coverage.Complete != nil &&
		coverage.StopReason != nil && *coverage.StopReason == "end_of_scope" &&
		coverage.Unreadable != nil && *coverage.Unreadable >= 0 &&
		coverage.Filters != nil && swathlist.ExcludesNothing(coverage.Exclusions)
}

// recordableTime is a manifest's time as an Instant, or nil when the record
// cannot keep it (swathrun.RecordableTime).
func recordableTime(value *time.Time) *time.Time {
	if value == nil || !swathrun.RecordableTime(*value) {
		return nil
	}
	return new(storage.Instant(*value))
}

// listingFigures are the figures of a whole listing; whole is false when
// some entry could not be counted in them.
type listingFigures struct {
	entries   int64
	files     int64
	size      *int64
	allocated *int64
	leftOut   storage.LeftOut
	whole     bool

	// complete is the walk's own account (listing.WalkSummary.Complete)
	// that it read every entry of the listing's scope, which swath's
	// reader gives only for a listing that filtered nothing.
	complete bool
}

// walkFigures walks every entry of dataset once and sums it as a refresh
// of the root sums a subtree: its files and objects, a hard-linked file
// once, their lengths, and, for a Filesystem, their space on disk. A
// Filesystem listing of names alone is counted by name (countNames).
// rootBlocks is the space on disk of the listing root's own directory,
// which a whole Filesystem listing adds; nil counts that directory as
// unmeasured.
func walkFigures(ctx context.Context, dataset *reader.Dataset, filesystem bool, prefix []byte, root string, rootBlocks *int64, linkedFiles int) (listingFigures, error) {
	inventory, err := swathsource.OpenInventory(dataset)
	if err != nil {
		return listingFigures{}, err
	}
	metadata := dataset.Metadata()
	if filesystem && collectedTier(metadata) == namesTier {
		return countNames(ctx, inventory, committedRows(metadata), stopsAtMounts(metadata))
	}

	var figures listingFigures
	if filesystem && len(prefix) == 0 && stopsAtMounts(metadata) {
		device, deviceErr := localfs.InventoryRootDevice(ctx, inventory)
		if deviceErr != nil {
			return listingFigures{}, deviceErr
		}
		if device == nil {
			device = openedRootDevice(ctx, root)
		}
		figures, err = tallyFilesystemScope(ctx, inventory, committedRows(metadata), prefix, device, linkedFiles)
	} else {
		figures, err = tallyListing(ctx, inventory, filesystem, committedRows(metadata), prefix, linkedFiles)
	}
	if err != nil {
		return listingFigures{}, err
	}

	if filesystem && len(prefix) == 0 && wholeScope(metadata.Scope) {
		return figures.withRootAllocation(usage.RootAllocation(rootBlocks))
	}

	return figures, nil
}

// withRootAllocation includes the whole Filesystem root's own blocks in the tally.
func (figures listingFigures) withRootAllocation(root usage.Allocation) (listingFigures, error) {
	if !root.Recorded() {
		figures.leftOut.UnmeasuredEntries++
		figures.allocated = knownAllocation(figures, figures.leftOut.UnmeasuredEntries)
	} else {
		var allocated int64
		if figures.allocated != nil {
			allocated = *figures.allocated
		}
		total, ok := replaceSum(allocated, 0, root.Bytes)
		if !ok {
			return listingFigures{}, errFigureInconsistent
		}
		figures.allocated = &total
	}
	return figures, nil
}

// walkPrefixFigures tallies an admitted Filesystem-relative prefix on the
// device on which the selected directory was verified.
func walkPrefixFigures(ctx context.Context, dataset *reader.Dataset, prefix []byte, device *uint64, linkedFiles int) (listingFigures, error) {
	inventory, err := swathsource.OpenInventory(dataset)
	if err != nil {
		return listingFigures{}, err
	}

	defer inventory.Close()

	return tallyFilesystemScope(ctx, inventory, committedRows(dataset.Metadata()), prefix, device, linkedFiles)
}

func tallyFilesystemScope(ctx context.Context, inventory swathsource.Lister, committed int64, prefix []byte, device *uint64, linkedFiles int) (listingFigures, error) {
	return tallyWalk(ctx, inventory, true, committed, prefix, 1, &swathlist.FilesystemRows{RootDevice: device}, linkedFiles)
}

// countNames walks every entry of a listing of names alone once and counts
// its files, one per name: the listing records no link count to tell a
// hard-linked file by, and no length or space on disk. Their length is
// unknown unless no file is counted, when it is 0, and so is the space on
// disk of every entry; both are counted as left out. The figures are whole
// when the walk read every entry the listing's parts commit (committed)
// and none is of a kind the listing did not read.
func countNames(ctx context.Context, inventory swathsource.Lister, committed int64, keptToDevice bool) (listingFigures, error) {
	var files, entries int64
	unknown := false
	walked, err := inventory.Walk(ctx, listing.WalkRequest{}, func(batch listing.WalkBatch) error {
		entries += int64(len(batch.Entries))
		for _, entry := range batch.Entries {
			switch entry.Kind {
			case listing.KindFile:
				files++
			case listing.KindUnknown:
				unknown = true
			case listing.KindDir:
				unknown = unknown || keptToDevice
			}
		}
		return nil
	})
	if err != nil {
		return listingFigures{}, err
	}

	figures := listingFigures{
		files:    files,
		leftOut:  storage.LeftOut{UnsizedFiles: files, UnmeasuredEntries: entries},
		whole:    entries == committed && !unknown,
		complete: walked.Complete,
	}
	figures.size = observation.Known(0, 0, files)
	return figures, nil
}

// tallyListing walks every entry of inventory once and sums it
// (walkFigures). An entry other than a file or object is fed without its
// length, which du would add to the files' (pageMeasure.add). The figures
// are not whole when the walk handed on another number of entries than
// the listing's parts commit (committed), when an entry is of a kind the
// listing did not read, or when a Filesystem's file lacks its space on
// disk, which the tally then leaves out of every figure. Whether the
// listing holds every entry of its source is its coverage's to say
// (listingCoverage, versionCoverage), not the walk's: a place a partial
// refreshed range records, which the walk hands on as an Unread, is
// counted there, and swath's reader
// does not call a walk of a filtered listing complete. A listing with more
// hard-linked files than a refresh remembers (maxLinkedFiles) is tallied
// again in key order, as a refresh of its root reads it, and its figures
// are those that refresh publishes when the limit stops it: of the entries
// taken before the stop, not whole, their space on disk a lower bound that
// leaves out a file without it. Their length is unknown, the stop or not,
// when a file they count lacks it. A walk the context ended is canceled, whatever stopped it.
func tallyListing(ctx context.Context, inventory swathsource.Lister, filesystem bool, committed int64, prefix []byte, linkedFiles int) (listingFigures, error) {
	figures, err := tallyWalk(ctx, inventory, filesystem, committed, prefix, 0, nil, linkedFiles)
	if errors.Is(err, du.ErrInodeLimit) {
		figures, err = tallyWalk(ctx, inventory, filesystem, committed, prefix, 1, nil, linkedFiles)
	}
	return figures, err
}

// tallyWalk is tallyListing's walk with workers (listing.WalkRequest). One
// worker walks in key order, and keeps what it took when it meets more
// hard-linked files than the tally remembers.
func tallyWalk(ctx context.Context, inventory swathsource.Lister, filesystem bool, committed int64, prefix []byte, workers int, scope *swathlist.FilesystemRows, linkedFiles int) (listingFigures, error) {
	tally, err := du.New(du.Options{Prefixes: []string{""}, MaxInodes: linkedFiles})
	if err != nil {
		return listingFigures{}, err
	}

	uncounted := false
	var entries int64
	var fed []listing.Entry
	walked, err := inventory.Walk(ctx, listing.WalkRequest{Prefix: prefix, Workers: workers}, func(batch listing.WalkBatch) error {
		entries += int64(len(batch.Entries))
		fed = fed[:0]
		for _, entry := range batch.Entries {
			if scope != nil {
				keep, uncertain := scope.Keep(entry)
				uncounted = uncounted || uncertain
				if !keep {
					continue
				}
			}
			if entry.Kind != listing.KindFile && entry.Kind != listing.KindObject {
				entry.Size = nil
			}
			if entry.Kind == listing.KindUnknown || filesystem && entry.Kind == listing.KindFile && entry.AllocatedBytes == nil {
				uncounted = true
			}
			fed = append(fed, entry)
		}
		return tally.Add(fed)
	})
	if err != nil && ctx.Err() != nil {
		return listingFigures{}, ctx.Err()
	}
	linksLeftOut := workers == 1 && errors.Is(err, du.ErrInodeLimit)
	if err != nil && !linksLeftOut {
		return listingFigures{}, err
	}
	results := tally.Result()
	if len(results) != 1 {
		return listingFigures{}, errors.New("local: the tally of a listing has no total")
	}

	totals := results[0]
	figures := listingFigures{
		entries:  entries,
		files:    totals.Files,
		whole:    !linksLeftOut && entries == committed && !uncounted && totals.Unidentified == 0,
		complete: walked.Complete,
	}
	figures.leftOut.UnsizedFiles = min(totals.SizeMissing, totals.Files)
	figures.size = observation.Known(totals.Size, totals.Files-figures.leftOut.UnsizedFiles, figures.leftOut.UnsizedFiles)
	if filesystem {
		figures.leftOut.UnmeasuredEntries = totals.AllocatedMissing
		figures.allocated = observation.Known(totals.Allocated, totals.Files, totals.AllocatedMissing)
	}
	return figures, nil
}

// knownAllocation is the space on disk of figures, a Filesystem's, when
// unmeasured entries have none recorded (reconcile.Known): unknown where
// figures know none, and otherwise of the files they count, each with its
// space on disk (tallyWalk).
func knownAllocation(figures listingFigures, unmeasured int64) *int64 {
	if figures.allocated == nil {
		return nil
	}
	return observation.Known(*figures.allocated, figures.files, unmeasured)
}
