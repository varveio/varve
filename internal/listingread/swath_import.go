// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"cmp"
	"context"
	"errors"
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

// importListings reads the listing of a commit: one that stays in an object
// store, pinned to the versions read, or a received one (readReceived). It
// writes nothing anywhere.
type importListings struct {
	// limits bound what an import reads and holds; nil is the default.
	limits *settings

	// received reads a received listing within receivedLimits, and never on the
	// server's disk where it says it was made.
	received bool
}

// ReadListing reads the manifest and has check judge it before it opens any
// part. It then checks every part (checkParts), and walks every entry once to
// sum the figures, so a value the reader refuses is never recorded. A whole
// Bucket listing in an object store is the exception: its figures are
// read from its manifest and footers (statedFigures), and no row is read
// but those its part checks read.
//
// Its errors are check's, unopenedPlace's for a place or a manifest that cannot
// be opened, and partFault's for the parts and their rows. A listing at fault
// otherwise is storage.ErrNotAListing. Only check's carries its cause: what a
// listing or a provider says never reaches an answer.
func (listings importListings) ReadListing(ctx context.Context, location string, binding storage.RefreshBinding, check storage.ManifestCheck) (storage.ImportedListing, error) {
	if listings.limits != nil && listings.limits.localOnly && RemoteLocation(location) {
		return storage.ImportedListing{}, readOnlyOperationRefusal()
	}
	var openRemote RemoteOpener
	if listings.limits != nil {
		openRemote = listings.limits.openRemote
	}
	return listings.read(ctx, binding, check, func(ctx context.Context, limits seekparquet.Limits) (*swathListing, func(), error) {
		return openImportListing(ctx, location, limits, openRemote)
	})
}

func (listings importListings) readReceived(ctx context.Context, folder func() (*os.Root, error), binding storage.RefreshBinding, check storage.ManifestCheck) (storage.ImportedListing, error) {
	return listings.read(ctx, binding, check, func(ctx context.Context, _ seekparquet.Limits) (*swathListing, func(), error) {
		root, err := folder()
		if err != nil {
			return nil, nil, err
		}
		return openReceivedListing(ctx, root, listings.limits.datasetLimits(0))
	})
}

func (listings importListings) readReceivedRemote(ctx context.Context, location string, binding storage.RefreshBinding, check storage.ManifestCheck) (storage.ImportedListing, error) {
	if listings.limits != nil && listings.limits.localOnly && RemoteLocation(location) {
		return storage.ImportedListing{}, readOnlyOperationRefusal()
	}
	var openRemote RemoteOpener
	if listings.limits != nil {
		openRemote = listings.limits.openRemote
	}
	return listings.read(ctx, binding, check, func(ctx context.Context, limits seekparquet.Limits) (*swathListing, func(), error) {
		return openReceivedRemoteListing(ctx, location, limits, openRemote)
	})
}

func (listings importListings) read(ctx context.Context, binding storage.RefreshBinding, check storage.ManifestCheck, open func(ctx context.Context, limits seekparquet.Limits) (*swathListing, func(), error)) (storage.ImportedListing, error) {
	source, err := bindingInventorySource(binding)
	if err != nil {
		return storage.ImportedListing{}, err
	}
	return admitted(ctx, listings.limits, func(ctx context.Context) (storage.ImportedListing, error) {
		limits := listings.limits.datasetLimits(listings.limits.importIndexLimit())
		if listings.received {
			limits = receivedLimitsWithin(listings.limits.datasetLimits(0))
		}
		opened, release, err := open(ctx, limits)
		if err != nil {
			return storage.ImportedListing{}, unopenedPlace(ctx, err)
		}
		defer release()
		opened.partsLimits = limits

		manifest, err := opened.importManifest(ctx, source, "", binding.OnThisMachine())
		manifest.received = listings.received
		if listings.received && manifest.taken {
			manifest.listing.Files = listedFiles(opened.dataset.SeekParquet().Metadata().Files())
		}
		if err == nil {
			err = check(manifest.listing)
		}
		if err != nil {
			return storage.ImportedListing{}, err
		}
		return opened.readParts(ctx, manifest, nil, listings.limits.linkedFileLimit(), rootVolumeReader{})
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
	return admitted(ctx, limits, func(ctx context.Context) (storage.ImportedListing, error) {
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
	return readOpenedListingWith(ctx, opened, source, runFolder, onThisMachine, volumeID, linkedFiles, rootVolumeReader{})
}

func readOpenedListingWith(ctx context.Context, opened *swathListing, source inventorySource, runFolder string, onThisMachine bool, volumeID *storage.VolumeID, linkedFiles int, probe rootVolumeReader) (storage.ImportedListing, error) {
	manifest, err := opened.importManifest(ctx, source, runFolder, onThisMachine)
	if err != nil {
		return storage.ImportedListing{}, err
	}
	return opened.readParts(ctx, manifest, volumeID, linkedFiles, probe)
}

// importedManifest is what an import learns from a listing's manifest, and
// where the folder it names is on this machine's disk.
type importedManifest struct {
	// taken is false when Swath did not write the manifest. Only its digest is
	// known then.
	taken    bool
	metadata reader.Metadata
	source   inventorySource

	// runFolder is the output folder of a listing made here, empty for one made
	// elsewhere.
	runFolder     string
	onThisMachine bool
	received      bool

	// listing holds the members the manifest settles; the rest are unset.
	listing storage.ImportedListing

	// scope is of a Filesystem listing made elsewhere, placed when it is of a
	// part. prefix is the key prefix of that part's rows.
	scope  filesystemImportScope
	prefix []byte
}

func (manifest importedManifest) madeHere() bool {
	return manifest.runFolder != ""
}

// importManifest reads the manifest of the listing opened, of source, and opens
// no part. For a listing of part of a Filesystem, it looks for the folder on
// this machine's disk.
func (listing *swathListing) importManifest(ctx context.Context, source inventorySource, runFolder string, onThisMachine bool) (importedManifest, error) {
	manifest := importedManifest{source: source, runFolder: runFolder, onThisMachine: onThisMachine}
	if listing.dataset != nil {
		manifest.metadata = listing.dataset.Metadata()
	}
	metadata := manifest.metadata
	if !metadata.Swath {
		manifest.listing.ManifestSHA256 = listing.manifest
		return manifest, ctx.Err()
	}
	manifest.taken = true

	read := storage.ImportedListing{
		ManifestSHA256: ManifestSHA256(metadata),
		Versions:       listsVersions(metadata.SchemaID),
		StatedBytes:    statedBytes(metadata),
		Whole:          wholeScope(metadata.Scope),
		Incomplete:     incompleteCoverage(metadata) != nil,
	}
	read.OfStorage, read.StorageMatch = listsStorage(source, metadata)
	provenance := swathsource.ProvenanceOf(metadata)
	started, finished := swathsource.ReadTimes(metadata)
	read.ListingStartedAt, read.ListingFinishedAt = recordableTime(started), recordableTime(finished)
	read.Provenance = provenance.Kind
	read.TimeBasis = provenance.TimeBasis
	read.ReportFormat = provenance.ReportFormat
	read.HierarchicalNamespace = swathsource.ListedHierarchicalNamespace(metadata)
	if metadata.Coverage != nil {
		read.PublishedAt = recordableTime(metadata.PublishedAt)
	}
	if storage.IsTreeSchema(source.schema) && read.Provenance == storage.ProvenanceExternal && read.ListingFinishedAt == nil && read.PublishedAt != nil {
		// Undated external & fsimage imports on remote/imported Filesystems
		// fall back to PublishedAt with stated time basis while keeping
		// CanEstablishAbsence false.
		read.ListingStartedAt = read.PublishedAt
		read.ListingFinishedAt = read.PublishedAt
		read.TimeBasis = storage.TimeBasisStated
	}

	switch filesystem := source.kind == "local"; {
	case manifest.madeHere():
		// A listing Varve made itself is of the Bucket as recorded,
		// partition and endpoint included: it is not matched by name.
		// A store report converted on the server keeps the storage match
		// its report metadata established rather than upgrading name_only
		// to exact.
		if read.Provenance != storage.ProvenanceStoreReport {
			read.StorageMatch = ""
		}
	case storage.IsTreeSchema(source.schema):
		manifest.prefix = scopeKey(metadata)
		if read.OfStorage {
			read.ScopePrefix = source.remoteTreeScope(metadata)
		}
	case !filesystem:
		manifest.prefix = scopeKey(metadata)
		if read.OfStorage {
			read.ScopePrefix = source.bucketScope(metadata)
		}
	default:
		manifest.scope = source.filesystemScope(metadata)
		if !manifest.scope.folderRelative && read.Whole {
			break
		}
		var err error
		if manifest.scope, err = placeFilesystemImportScope(ctx, metadata, source, onThisMachine); err != nil {
			return importedManifest{}, err
		}
		manifest.prefix = scopeKey(metadata)
		read.Whole = false
		read.OfStorage, read.ScopePrefix, read.NotOneFilesystem = manifest.scope.ofStorage, manifest.scope.prefix, manifest.scope.notOneFilesystem
	}
	manifest.listing = read
	return manifest, nil
}

// readParts checks every part of the listing of manifest, and then reads its
// rows for the members the manifest does not settle.
func (listing *swathListing) readParts(ctx context.Context, manifest importedManifest, volumeID *storage.VolumeID, linkedFiles int, probe rootVolumeReader) (storage.ImportedListing, error) {
	source, metadata, madeHere := manifest.source, manifest.metadata, manifest.madeHere()
	filesystem := source.kind == "local"
	if !manifest.taken {
		return storage.ImportedListing{}, notAListing(ctx)
	}
	if err := listing.checkParts(ctx, madeHere); err != nil {
		return storage.ImportedListing{}, listing.unreadPart(ctx, err, madeHere)
	}

	read := manifest.listing
	read.VolumeID = volumeID
	var err error
	if read.Snapshot, err = listing.snapshot(); err != nil {
		return storage.ImportedListing{}, notAListing(ctx)
	}
	scope := manifest.scope
	if scope.device != nil && scope.prefix != "" {
		if scope, err = scope.checkDevices(ctx, listing.dataset); err != nil {
			return storage.ImportedListing{}, listing.unreadPart(ctx, err, madeHere)
		}
		read.OfStorage, read.ScopePrefix = scope.ofStorage, scope.prefix
	}

	figures, err := listing.importFigures(ctx, manifest, scope, linkedFiles, probe)
	if err != nil {
		return storage.ImportedListing{}, listing.unreadPart(ctx, err, madeHere)
	}
	// A prefix walk omits rows outside its range. Refuse a manifest that
	// committed any of those rows instead of publishing a partial receipt.
	if len(manifest.prefix) > 0 && figures.entries != committedRows(metadata) {
		return storage.ImportedListing{}, notAListing(ctx)
	}
	read.FileCount, read.SizeBytes, read.AllocatedBytes, read.LeftOut = figures.files, figures.size, figures.allocated, figures.leftOut

	if read.OfStorage && read.Whole && madeHere && filesystem {
		metadata = managedRunCoverage(metadata, source.root, manifest.runFolder)
	}
	if metadata.Coverage != nil {
		// Such a listing of another machine's Filesystem stopped where the
		// Filesystem does: it is the top of its mount there.
		ownBoundary := madeHere || filesystem && !manifest.onThisMachine && read.OfStorage && read.Whole
		read.Full, read.UnreadEntriesOnly, err = versionListingCoverageWith(ctx, metadata, figures, source, ownBoundary, scope.prefix != "", volumeID, probe)
		if err != nil {
			return storage.ImportedListing{}, listing.unreadPart(ctx, err, madeHere)
		}
	}
	return read, nil
}

// importFigures are the figures of the listing of manifest, whose scope,
// checked, is scope. For a whole Bucket listing in an object store whose
// schema commits one current object per row
// (reader.SchemaSpec.RowsAreCurrentObjects) they are statedFigures, else of
// every row.
func (listing *swathListing) importFigures(ctx context.Context, manifest importedManifest, scope filesystemImportScope, linkedFiles int, probe rootVolumeReader) (listingFigures, error) {
	source, metadata := manifest.source, manifest.metadata
	filesystem := source.kind == "local"
	switch {
	case listing.objects != nil && !manifest.received && !filesystem && metadata.SchemaID == source.schema && wholeScope(metadata.Scope) && len(metadata.RefreshedRanges) == 0 && rowsAreCurrentObjects(metadata.SchemaID):
		figures, ok := statedFigures(metadata)
		if !ok {
			return listingFigures{}, notAListing(ctx)
		}
		return figures, nil
	case filesystem && len(manifest.prefix) > 0 && scope.prefix != "":
		// Reopen the admitted folder to establish its holding device for the tally.
		canonical, device, _ := placeImportFolder(ctx, source.root, scope.prefix)
		if device == nil || canonical != scope.prefix {
			return listingFigures{}, notAListing(ctx)
		}
		return walkPrefixFigures(ctx, listing.dataset, manifest.prefix, device, linkedFiles)
	}

	var root string
	if filesystem && (manifest.madeHere() || manifest.onThisMachine && source.acceptSource(metadata) == nil) {
		root = source.root
	}
	rootBlocks := manifestRootAllocatedBytes(metadata)
	if scope.folderRelative {
		// Every reader of the folder counts its own directory as unmeasured.
		rootBlocks = nil
	}
	return walkFiguresWith(ctx, listing.dataset, listing.walkWorkers, filesystem, manifest.prefix, root, rootBlocks, linkedFiles, probe)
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

// unreadPart is the error of err, met reading the parts of the listing: in a
// listing Varve made itself (madeHere), unopenedListing's; in an imported
// one, partFault's, of any of its files.
func (listing *swathListing) unreadPart(ctx context.Context, err error, madeHere bool) error {
	if madeHere {
		return unopenedListing(ctx, err)
	}
	return partFault(ctx, err, listing.source(), listing.dataset.SeekParquet().Metadata().Files())
}

// checkParts checks every part of the listing before an import reads it. A
// remote listing's checks pin each part and keep the import's index allowance
// together (partsLimits). A local listing made elsewhere first has each file it
// names there and of its size. A remote one learns that as it reads them:
// asking first would double its requests.
func (listing *swathListing) checkParts(ctx context.Context, madeHere bool) error {
	if listing.objects != nil {
		limits := listing.partsLimits
		limits.IndexMemory = cmp.Or(limits.IndexMemory, importIndexCeiling)
		return checkRemoteParts(ctx, listing.dataset, listing.objects, limits, listing.walkWorkers)
	}
	if !madeHere {
		if err := checkPartFiles(ctx, listing.folder, listing.dataset.SeekParquet().Metadata().Files()); err != nil {
			return err
		}
	}
	return listing.dataset.CheckSchema(ctx)
}

// rowsAreCurrentObjects reports whether every row committed by a manifest of
// schema is a current object (not a directory, hardlink, or version row), so
// statedFigures may take the manifest row count directly.
func rowsAreCurrentObjects(schema reader.SchemaID) bool {
	spec, ok := reader.Schema(schema)
	return ok && spec.RowsAreCurrentObjects()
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
// complete as a walk would find them (swathsource.ReadEverything). ok is false when
// the schema's rows are not all current objects (rowsAreCurrentObjects) or when the parts
// commit no count of rows (committedRows).
func statedFigures(metadata reader.Metadata) (listingFigures, bool) {
	if !rowsAreCurrentObjects(metadata.SchemaID) {
		return listingFigures{}, false
	}
	files := committedRows(metadata)
	if files < 0 {
		return listingFigures{}, false
	}
	return listingFigures{
		entries:  files,
		files:    files,
		size:     observation.Known(0, 0, files),
		whole:    true,
		complete: swathsource.ReadEverything(metadata.Coverage),
	}, true
}

// listingCoverage qualifies a completed listing only when both its manifest
// and the walk of its committed rows account for every shortfall. A filter
// that kept a Filesystem's listing to one filesystem filtered nothing out of it
// when ownBoundary says the Filesystem stops where the filter did.
func listingCoverage(ctx context.Context, coverage reader.Coverage, figures listingFigures, source inventorySource, ownBoundary bool, scopedFilesystem bool, volumeID *storage.VolumeID) (bool, *int64, error) {
	return listingCoverageWith(ctx, coverage, figures, source, ownBoundary, scopedFilesystem, volumeID, rootVolumeReader{})
}

func listingCoverageWith(ctx context.Context, coverage reader.Coverage, figures listingFigures, source inventorySource, ownBoundary bool, scopedFilesystem bool, volumeID *storage.VolumeID, probe rootVolumeReader) (bool, *int64, error) {
	if !figures.whole || !swathsource.ReachedScopeEnd(coverage) {
		return false, nil, nil
	}
	filtered := len(coverage.Filters) != 0
	if filtered && !scopedFilesystem && (!ownBoundary || !source.acceptsFilters(coverage.Filters)) {
		return false, nil, nil
	}
	unread := *coverage.Unreadable
	if *coverage.Complete != (unread == 0) {
		return false, nil, nil
	}

	if filtered && !scopedFilesystem && volumeID != nil {
		_, liveID, err := probe.read(ctx, source.root, true)
		if err != nil || storage.DifferentVolumeID(volumeID, liveID) {
			return false, nil, err
		}
	}

	if unread != 0 {
		return false, &unread, nil
	}
	return filtered || scopedFilesystem || figures.complete || (storage.IsTreeSchema(source.schema) && swathsource.ReadEverything(&coverage)), nil, nil
}

// versionListingCoverageWith is listingCoverageWith of metadata, a version of a
// listing, with its partial ranges counted (versionCoverage). When the
// version's count of unread entries is not exact (listingUnread.counted)
// it is a lower bound: no figure may say they are the only reason, and
// how many, so the count is nil.
func versionListingCoverageWith(ctx context.Context, metadata reader.Metadata, figures listingFigures, source inventorySource, ownBoundary bool, scopedFilesystem bool, volumeID *storage.VolumeID, probe rootVolumeReader) (bool, *int64, error) {
	full, unreadOnly, err := listingCoverageWith(ctx, *versionCoverage(metadata), figures, source, ownBoundary, scopedFilesystem, volumeID, probe)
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
	return (rootVolumeReader{}).readDevice(ctx, root)
}

// rootVolumeReader reads the two kinds of evidence available on an opened
// root: its filesystem device and its platform volume ID. The zero value uses
// the platform's own device and volume observations.
type rootVolumeReader struct {
	device func(*os.File) (uint64, bool)
	id     func(context.Context, *os.File) (*storage.VolumeID, error)
}

func (probe rootVolumeReader) readDevice(ctx context.Context, root string) *uint64 {
	device, _, _ := probe.read(ctx, root, false)
	return device
}

// read reads the device and, when requested, the volume ID independently from
// one opened root. Each is nil when unknown.
func (probe rootVolumeReader) read(ctx context.Context, root string, probeID bool) (*uint64, *storage.VolumeID, error) {
	if root == "" {
		return nil, nil, nil
	}
	opened, err := localfs.OpenDirectory(ctx, root)
	if err != nil {
		return nil, nil, nil
	}
	defer func() { _ = opened.Close() }()

	deviceFn := probe.device
	if deviceFn == nil {
		deviceFn = openedDirectoryDevice
	}
	var device *uint64
	if found, known := deviceFn(opened); known {
		device = &found
	}

	if !probeID {
		return device, nil, nil
	}

	if probe.id != nil {
		volumeID, err := probe.id(ctx, opened)
		return device, volumeID, err
	}
	var native swathlocal.VolumeProbe
	volumeID, err := native.ReadVolumeID(ctx, opened)
	return device, volumeID, err
}

// statedBytes is the size of a listing's manifest and of each file it names
// once, by the sizes it gives, at most the largest int64.
func statedBytes(metadata reader.Metadata) int64 {
	total := int64(len(metadata.Manifest.Manifest))
	for _, file := range metadata.Manifest.Files() {
		if file.Bytes > math.MaxInt64-total {
			return math.MaxInt64
		}
		total += file.Bytes
	}
	return total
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
	if !errors.As(err, &errno) || isUnopenableListingPath(err) {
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
// in api/v1/spec/api/commitInventory-checks.md). A listing of another
// provider or another name is of other storage (commitInventory, other_storage).
func listsStorage(source inventorySource, metadata reader.Metadata) (bool, storage.InventoryStorageMatch) {
	if metadata.SchemaID != source.schema || source.acceptSource(metadata) != nil {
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
// unmeasured. Its walks use at most workers workers, zero for the
// reader's default (swathsource.OpenBoundedInventory).
func walkFigures(ctx context.Context, dataset *reader.Dataset, workers int, filesystem bool, prefix []byte, root string, rootBlocks *int64, linkedFiles int) (listingFigures, error) {
	return walkFiguresWith(ctx, dataset, workers, filesystem, prefix, root, rootBlocks, linkedFiles, rootVolumeReader{})
}

func walkFiguresWith(ctx context.Context, dataset *reader.Dataset, workers int, filesystem bool, prefix []byte, root string, rootBlocks *int64, linkedFiles int, probe rootVolumeReader) (listingFigures, error) {
	inventory, err := swathsource.OpenBoundedInventory(dataset, workers)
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
			device = probe.readDevice(ctx, root)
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
		storage.CountEntries(ctx, len(batch.Entries), 0)
		for _, entry := range batch.Entries {
			switch entry.Kind {
			case listing.KindFile:
				files++
			case listing.KindUnknown:
				unknown = true
			case listing.KindDir:
				unknown = unknown || keptToDevice
			case listing.KindSymlink, listing.KindHardlink, listing.KindOther:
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
		var bytes int64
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
			if !filesystem {
				// Non-filesystem schemas (object stores and trees) carry logical
				// sizes without local POSIX allocation or link-count identity.
				entry.AllocatedBytes = nil
				if entry.Kind == listing.KindFile {
					entry.Kind = listing.KindObject
				}
			}
			if entry.Size != nil {
				bytes += *entry.Size
			}
			fed = append(fed, entry)
		}
		storage.CountEntries(ctx, len(batch.Entries), bytes)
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
