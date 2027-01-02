// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathremote"
	"github.com/varveio/varve/internal/swathsource"
)

// errInvalidBrowseInventory reports an inventory handle that cannot name the
// dataset it recorded: a remote handle without pins, a local one with pins
// or a relative path, or a manifest hash that is not a SHA-256.
var errInvalidBrowseInventory = errors.New("attached Swath inventory does not match its handle")

// swathListing is one admitted swath dataset, read through the swath reader
// module: a whole-bucket listing source for an import, and the dataset an
// attached inventory is browsed and refreshed from. A remote dataset is read
// through objects, whose pins are the handle's snapshot; a local one through
// folder, opened as an import opens it so that no link in its location is
// followed, which must not change while it is attached. published and
// manifest are the dataset's identity as the handle records it: its
// publication time and the SHA-256 of its manifest bytes. An import's dataset
// is nil when its manifest is not one the reader takes (readManifest).
type swathListing struct {
	dataset   *reader.Dataset
	objects   *swathremote.ObjectSource
	folder    *ImportFolder
	published time.Time
	manifest  string

	// walkWorkers is the most workers a walk or a summary of the listing uses, zero for the
	// reader's default.
	walkWorkers int

	// partsLimits are the reader's limits of an import's checks of a
	// remote listing's parts, whose IndexMemory they keep together
	// (checkRemoteParts); a zero IndexMemory is importIndexCeiling.
	partsLimits seekparquet.Limits

	// parsed guards metadata, the dataset's metadata as Metadata first
	// read it.
	parsed   sync.Once
	metadata reader.Metadata

	viewOnce sync.Once
	view     swathsource.Inventory
	viewErr  error
}

// Metadata is the dataset's metadata, read once for the listing: swath's
// reader parses the manifest's extensions again at every call
// (reader.Dataset.Metadata), which costs in proportion to the manifest. The
// value is shared by every caller, which must not change it.
func (listing *swathListing) Metadata() reader.Metadata {
	listing.parsed.Do(func() {
		listing.metadata = listing.dataset.Metadata()
	})
	return listing.metadata
}

// inventory is the listing's shared view, within its walkWorkers, opened once
// because opening it parses and hashes the manifest. Readers may use and close
// it independently, because the listing owns the dataset.
func (listing *swathListing) inventory() (swathsource.Inventory, error) {
	listing.viewOnce.Do(func() {
		listing.view, listing.viewErr = swathsource.OpenBoundedInventory(listing.dataset, listing.walkWorkers)
	})
	return listing.view, listing.viewErr
}

// openSwathListing admits the dataset at a local directory or remote location
// for an attachment or an import as source's inventory and reports every
// failure, other than cancellation, as an invalid inventory. Its schema and
// manifest are checked first, so a versions listing or another resource's
// listing is refused by name before any part is read. Every part is then
// checked (reader.Dataset.CheckSchema), which opens each one through the
// remote source, so its snapshot holds the manifest and every part before a
// handle records it.
func openSwathListing(ctx context.Context, location string, source inventorySource, reads DatasetReads) (*swathListing, error) {
	return admitSwathListing(ctx, location, nil, source, source.acceptWhole, reads)
}

// admitSwathListing opens the dataset at location and admits it when its
// schema is source's, accept passes its manifest, and every part checks
// against the schema. When snapshot holds a remote dataset's recorded pins,
// every read goes through them.
func admitSwathListing(ctx context.Context, location string, snapshot []byte, source inventorySource, accept func(reader.Metadata) error, reads DatasetReads) (*swathListing, error) {
	listing, err := checkSwathListing(ctx, location, snapshot, source, accept, reads)
	var portable *apierr.Error
	if errors.As(err, &portable) {
		return nil, portable
	}
	if err != nil {
		return nil, swathOpenError(ctx, err)
	}
	return listing, nil
}

func checkSwathListing(ctx context.Context, location string, snapshot []byte, source inventorySource, accept func(reader.Metadata) error, reads DatasetReads) (*swathListing, error) {
	listing, err := openDataset(ctx, location, snapshot, nil, reads)
	if err != nil {
		return nil, err
	}

	metadata := listing.Metadata()
	err = source.checkSchema(metadata.SchemaID)
	if err == nil {
		err = accept(metadata)
	}
	if err == nil {
		err = listing.dataset.CheckSchema(ctx)
	}
	if err != nil {
		return nil, errors.Join(err, listing.Close())
	}

	listing.published = storage.Instant(*metadata.PublishedAt)
	listing.manifest = ManifestSHA256(metadata)
	return listing, nil
}

// reopenSwathListing opens an attached inventory again for its handle, at
// the version it records (openRecordedDataset), without hashing parts: a
// remote dataset through a source restored from the recorded pins, which
// refuses any file whose stored version changed. The opening refuses a
// manifest that is not the handle's; the dataset must still agree with the
// recorded scope and source, and its publication time must be the handle's
// to the microsecond (storage.Instant), so a local directory replaced
// since it was attached is refused rather than served under the old
// handle.
// A snapshot of another encoding is refused with objfile.ErrInvalidSnapshot
// and is never re-pinned. Every part's footer is then checked, as at
// admission, but for a dataset whose parts are already proven
// (checkOpenedParts). A remote dataset keeps the bytes it reads in cache,
// which may be nil. It reads as reads says.
func reopenSwathListing(ctx context.Context, handle storage.InventoryHandleRecord, source inventorySource, cache *objfile.ByteCache, reads DatasetReads) (*swathListing, error) {
	if err := checkHandleShape(handle); err != nil {
		return nil, err
	}
	listing, err := openRecordedDataset(ctx, handle, cache, reads)
	if err != nil {
		return nil, err
	}

	err = checkRecordedListing(ctx, listing, source, handle)
	if err == nil {
		if published := *listing.Metadata().PublishedAt; !storage.Instant(published).Equal(storage.Instant(handle.PublishedAt)) {
			err = refuseInventory("not the attached dataset: published_at %s, attached %s", published.UTC().Format(time.RFC3339Nano), handle.PublishedAt.UTC().Format(time.RFC3339Nano))
		}
	}
	if err != nil {
		return nil, errors.Join(err, listing.Close())
	}

	listing.published = handle.PublishedAt
	listing.manifest = handle.ManifestSHA256
	return listing, nil
}

// checkRecordedListing refuses listing, opened for handle, where a read of
// source may not take it: its schema, its scope and what it covers
// (acceptRecordedScope), and its parts (checkOpenedParts). It is the one check of
// a listing in use and of one about to be (CheckListing), so that what use accepts
// each read opens. The manifest of a listing it accepts has a publication time.
func checkRecordedListing(ctx context.Context, listing *swathListing, source inventorySource, handle storage.InventoryHandleRecord) error {
	metadata := listing.Metadata()
	if metadata.SchemaID != source.schema {
		if source.schema == "" {
			return refuseInventory("%w: schema %s", errUnknownProviderSchema, metadata.SchemaID)
		}
		return refuseInventory("schema %s, expected %s", metadata.SchemaID, source.schema)
	}
	if err := source.acceptRecordedScope(metadata, handle.ScopePrefix); err != nil {
		return err
	}
	return checkOpenedParts(ctx, listing, handle)
}

// checkOpenedParts checks every part of listing, opened for handle, against
// its schema (reader.Dataset.CheckSchema), unless they are already proven:
// by the version's writing (writtenVersion) or by the pins of a remote
// dataset (pinnedParts). An opening then reads the manifest alone, whatever
// the number of files it names, and a read checks the footer of each file
// it touches and every value it decodes, as the reader does of any part.
func checkOpenedParts(ctx context.Context, listing *swathListing, handle storage.InventoryHandleRecord) error {
	if writtenVersion(handle, listing.Metadata()) || pinnedParts(handle) {
		return nil
	}
	return listing.dataset.CheckSchema(ctx)
}

// pinnedParts reports whether handle names a remote dataset. Its admission
// checked every part, an import by its footer, columns and key bounds
// (checkRemoteParts), and recorded each one's size and stored version
// (swathListing.snapshot), and its source, restored from those pins, opens
// no other file and refuses one whose stored version changed
// (objfile.ErrObjectChanged) at the read that touches it. The bytes a
// reopening would check are therefore the ones admission checked; the
// other keys and values of a part are checked by the read that decodes
// them. A local directory has no pins, so its parts are checked at each
// opening.
func pinnedParts(handle storage.InventoryHandleRecord) bool {
	return RemoteLocation(handle.Location) && len(handle.Snapshot) != 0
}

// writtenVersion reports whether metadata, of the dataset opened for
// handle, is a version a refresh of a folder or prefix wrote into a
// managed or received inventory on this machine. Its opening verified the
// manifest's bytes against the digest the record holds and its lineage from the
// listing's manifest.json (reader.OpenSnapshot). That manifest names only files
// proven before it was recorded:
//
//   - the listing's parts, checked against the schema when it was admitted
//     (checkSwathListing) or received.
//   - a file that swath wrote here for each refresh, checked against a part the
//     version keeps (Dataset.ReplaceSpans).
//   - a file that a client's patch carried, read in full and checked against the
//     schema (refresh.ApplyPatch).
func writtenVersion(handle storage.InventoryHandleRecord, metadata reader.Metadata) bool {
	return (handle.Managed || handle.Received) && !RemoteLocation(handle.Location) && metadata.InitialManifestSHA256 != nil
}

// RemoteOpener opens the dataset root at location through an ObjectSource of
// the caller's own. Returning (nil, nil) falls back to the default provider
// opener (swathremote.OpenObjects or OpenAnonymousObjects). An error is final.
//
// It is asked for external locations too, on signed reads, and is not told
// which locations are external. It must recognize those of its host's own
// store, and refuse any other or answer it with (nil, nil), which reads it with
// the default provider credentials. An unsigned read asks it only for an
// inventory the record keeps.
//
// snapshot holds the pins recorded for the listing, or is nil at its first
// read. The source must be restored from it (swathremote.OpenObjectsFrom), or a
// file changed since is read and not refused.
type RemoteOpener func(ctx context.Context, location string, snapshot []byte, cache *objfile.ByteCache) (*swathremote.ObjectSource, error)

// DatasetReads say how a listing is read: with the reader's limits.
type DatasetReads struct {
	// Limits are the reader's limits; a zero field is its default.
	Limits seekparquet.Limits
	// openRemote is Options.OpenRemote.
	openRemote RemoteOpener
	// inRecord records that the current open is for a managed or received
	// inventory stored in the host's own store rather than an external bucket.
	inRecord bool
	// localOnly, set by New from Options.LocalOnly, refuses a dataset
	// kept in an object store before anything of it is read
	// (openDataset).
	localOnly bool

	// checkRemote is Options.CheckRemote.
	checkRemote func(ctx context.Context, location string) error

	// listingHome and listingHomeFolder, when set from Options, anchor reads of
	// managed and received datasets under listingHome to listingHomeFolder.
	listingHome       string
	listingHomeFolder *localfs.Folder

	// storageID and inventoryID identify the inventory being read so a
	// local-only refusal carries the required storage_id and inventory_id.
	storageID   extid.StorageID
	inventoryID *extid.Payload
}

// forInventory attaches the storage and inventory identity to reads so a
// local-only refusal carries storage_id and inventory_id.
func (reads DatasetReads) forInventory(id extid.StorageID, inventoryID *extid.Payload) DatasetReads {
	reads.storageID = id
	reads.inventoryID = inventoryID
	return reads
}

// ReadOnlyDatasets bounds the dataset caches kept by a read-only server for
// each opened inventory. Structural limits keep the reader's defaults; cache
// bounds never refuse a read and instead reload past the cache cap.
var ReadOnlyDatasets = DatasetReads{
	Limits: seekparquet.Limits{
		OffsetIndexMemory:    32 << 20,
		PageIndexCacheMemory: 16 << 20,
	},
}

func (reads DatasetReads) check(ctx context.Context, location string) error {
	if reads.checkRemote == nil || !RemoteLocation(location) {
		return nil
	}
	return reads.checkRemote(ctx, location)
}

// recordedIndexCeiling bounds the key indexes a read of a recorded dataset
// keeps, unless a composition's settings say less. It is that of a listing kept
// in place (api/v1/spec/api/commitInventory-checks.md#what-the-server-reads). A
// received listing has a lower one (receivedLimits).
const recordedIndexCeiling = 1 << 30

// recordedReads are limits' DatasetReads of a recorded dataset opened
// again.
func (limits *settings) recordedReads() DatasetReads {
	reads := DatasetReads{Limits: limits.datasetLimits(limits.recordedIndexLimit())}
	if limits != nil {
		reads.localOnly, reads.checkRemote = limits.localOnly, limits.checkRemote
		reads.openRemote = limits.openRemote
		reads.listingHome, reads.listingHomeFolder = limits.listingHome, limits.listingHomeFolder
	}
	return reads
}

// openDataset opens the dataset at location, reading only its manifest: a
// local directory through the folder an import opens (OpenImportFolder),
// which refuses a link anywhere in location, or a remote dataset through a
// source that pins each file it opens, restored from snapshot when one is
// given, and keeps the bytes it reads in cache, which may be nil. It reads
// as reads says.
func openDataset(ctx context.Context, location string, snapshot []byte, cache *objfile.ByteCache, reads DatasetReads) (*swathListing, error) {
	if !RemoteLocation(location) {
		return openLocalDataset(ctx, location, reads.Limits)
	}
	if reads.localOnly {
		return nil, remoteInventoryRefusal(reads.storageID, reads.inventoryID)
	}

	return openRemoteDataset(ctx, location, snapshot, cache, seekparquet.OpenOptions{ManifestPath: seekparquet.ManifestName, Limits: reads.Limits}, reads.openRemote, reads.inRecord)
}

// openLocalDataset opens the dataset in the folder at location with the
// reader's limits, which the listing closes after its dataset; an error
// closes the folder.
func openLocalDataset(ctx context.Context, location string, limits seekparquet.Limits) (*swathListing, error) {
	folder, err := OpenImportFolder(ctx, location)
	if err != nil {
		return nil, missingDataset(err)
	}
	dataset, err := reader.Open(ctx, folder, seekparquet.OpenOptions{ManifestPath: seekparquet.ManifestName, Limits: limits})
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			err = fmt.Errorf("%w: %w", errManifestPermission, err)
		}
		return nil, errors.Join(missingDataset(err), folder.Close())
	}
	return &swathListing{dataset: dataset, folder: folder}, nil
}

// openRemoteDataset opens the remote dataset at location with options, as
// openDataset does: through a source that pins each file it opens,
// restored from snapshot when one is given, keeping the bytes it reads in
// cache, which may be nil.
func openRemoteDataset(ctx context.Context, location string, snapshot []byte, cache *objfile.ByteCache, options seekparquet.OpenOptions, openRemote RemoteOpener, inRecord bool) (*swathListing, error) {
	objects, err := openRemoteObjects(ctx, location, snapshot, cache, openRemote, inRecord)
	if err != nil {
		return nil, err
	}
	dataset, err := reader.Open(ctx, objects, options)
	if err != nil {
		return nil, errors.Join(missingDataset(err), objects.Close())
	}
	return &swathListing{dataset: dataset, objects: objects}, nil
}

// remoteRefusal is the refusal of reads that are local only
// (Options.LocalOnly) to read an inventory kept in an object store, since
// each read of it can bill the account that hosts it: READ_ONLY with reason
// remote_inventory and the required storage_id and inventory_id.
func remoteRefusal(id extid.StorageID, inventoryID extid.Payload) error {
	return apierr.New(apierr.CodeReadOnly, "This Varve server is read-only and reads no inventory kept in an object store.", map[string]any{
		"reason":       storage.ReadOnlyRemoteInventory,
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(inventoryID).String(),
	})
}

// readOnlyOperationRefusal refuses a local-only remote operation that has no
// storage/inventory identity (such as an import or write-path metadata read)
// without emitting remote_inventory missing its required IDs.
func readOnlyOperationRefusal() error {
	return apierr.New(apierr.CodeReadOnly, "This Varve server is read-only and reads no inventory kept in an object store.", map[string]any{
		"reason": "operation",
	})
}

// remoteInventoryRefusal returns remoteRefusal when both storage and inventory
// IDs are known, and readOnlyOperationRefusal otherwise.
func remoteInventoryRefusal(id extid.StorageID, inventoryID *extid.Payload) error {
	if id.Type != "" && inventoryID != nil {
		return remoteRefusal(id, *inventoryID)
	}
	return readOnlyOperationRefusal()
}

// openRemoteObjects opens the objects of the remote dataset at location
// through its recorded pins. For an unsigned read of an external location
// (storage.UnsignedInventoryRead(ctx) with !inRecord), openRemote is bypassed
// and OpenAnonymousObjects is used directly so anonymous reads never use
// provider credentials. Managed and received datasets stored in the host's
// own store (inRecord) still consult openRemote.
func openRemoteObjects(ctx context.Context, location string, snapshot []byte, cache *objfile.ByteCache, openRemote RemoteOpener, inRecord bool) (*swathremote.ObjectSource, error) {
	unsigned := storage.UnsignedInventoryRead(ctx)
	if openRemote != nil && (!unsigned || inRecord) {
		objects, err := openRemote(ctx, location, snapshot, cache)
		if err != nil || objects != nil {
			return objects, err
		}
	}
	open := swathremote.OpenObjects
	if unsigned {
		open = swathremote.OpenAnonymousObjects
	}
	return open(ctx, location, snapshot, cache)
}

// recheckPinnedManifest proves the manifest of the remote dataset handle
// names is still the pinned one, without reading it.
func recheckPinnedManifest(ctx context.Context, handle storage.InventoryHandleRecord, reads DatasetReads) error {
	objects, err := openRemoteObjects(ctx, handle.Location, handle.Snapshot, nil, reads.openRemote, handle.Managed || handle.Received)
	if err != nil {
		return err
	}
	manifest, err := objects.Open(ctx, seekparquet.ManifestName)
	if err != nil {
		return errors.Join(missingDataset(err), objects.Close())
	}
	return errors.Join(manifest.Close(), objects.Close())
}

// ManifestSHA256 is the hex SHA-256 of the manifest bytes the reader read.
func ManifestSHA256(metadata reader.Metadata) string {
	sum := sha256.Sum256(metadata.Manifest.Manifest)
	return hex.EncodeToString(sum[:])
}

// checkHandleShape refuses a handle whose shape does not match its
// location: a remote handle without pins, a local one with pins or a
// relative path, or a manifest hash that is not a SHA-256.
func checkHandleShape(handle storage.InventoryHandleRecord) error {
	remote := RemoteLocation(handle.Location)
	sum, err := hex.DecodeString(handle.ManifestSHA256)
	switch {
	case err != nil || len(sum) != sha256.Size,
		remote && len(handle.Snapshot) == 0,
		!remote && (len(handle.Snapshot) != 0 || !filepath.IsAbs(handle.Location)):
		return errInvalidBrowseInventory
	}
	return nil
}

func (listing *swathListing) source() seekparquet.Source {
	if listing.objects != nil {
		return listing.objects
	}
	return listing.folder
}

// readManifest sets the listing's dataset to the one of manifest, the bytes
// that source gives for its manifest, and its digest to theirs. The digest is
// set even when the reader does not take them.
func (listing *swathListing) readManifest(ctx context.Context, source seekparquet.Source, manifest []byte, options seekparquet.OpenOptions) {
	sum := sha256.Sum256(manifest)
	listing.manifest = hex.EncodeToString(sum[:])
	if dataset, err := reader.Open(ctx, source, options); err == nil {
		listing.dataset = dataset
	}
}

// snapshot returns a remote listing's recorded pins, or nil for a local one.
func (listing *swathListing) snapshot() ([]byte, error) {
	if listing.objects == nil {
		return nil, nil
	}
	return listing.objects.Snapshot()
}

// Close closes the dataset, which cancels and waits for its reads, and then
// releases the remote source or the local folder.
func (listing *swathListing) Close() error {
	if listing == nil {
		return nil
	}
	var err error
	if listing.dataset != nil {
		err = listing.dataset.Close()
	}
	if listing.objects != nil {
		err = errors.Join(err, listing.objects.Close())
	}
	if listing.folder != nil {
		err = errors.Join(err, listing.folder.Close())
	}
	return err
}

// RemoteLocation reports whether a dataset location names an object store
// (s3://, gs:// or az://) rather than a folder on this machine.
func RemoteLocation(location string) bool {
	return strings.HasPrefix(location, "s3://") || strings.HasPrefix(location, "gs://") || strings.HasPrefix(location, "az://")
}

// invalidInventory reports whether err refuses the dataset as it is, so the
// recovery is to attach another: the reader's refusals (reader.IsRefusal,
// SeekParquet's included), a key or row the listing view refuses
// (listing.ErrInvalidPage), varve's own (errRefusedInventory: another
// source, a partial listing, or not the dataset the handle recorded), a
// stored file that changed since it was pinned, recorded pins objfile cannot
// restore, or a handle that names no dataset. An unsupported feature,
// permission, network and cancellation errors are not refusals.
func invalidInventory(err error) bool {
	return reader.IsRefusal(err) || errors.Is(err, listing.ErrInvalidPage) || errors.Is(err, errRefusedInventory) ||
		errors.Is(err, objfile.ErrObjectChanged) || errors.Is(err, objfile.ErrInvalidSnapshot) ||
		errors.Is(err, errInvalidBrowseInventory)
}

func swathOpenError(ctx context.Context, cause error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return invalidSwathDataset(cause)
}

// swathImportError maps a failed read of an imported Swath directory, as the
// streamed import maps it: cancellation and portable errors pass through, a
// dataset the reader refuses or cannot read is the import's invalid-inventory
// error with its reason, and any other failure is UNAVAILABLE.
func swathImportError(ctx context.Context, cause error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := unsupportedFeature(cause); ok || invalidInventory(cause) {
		return invalidSwathDataset(cause)
	}
	var portable *apierr.Error
	if errors.As(cause, &portable) {
		return cause
	}
	return apierr.Wrap(apierr.CodeUnavailable, "Swath inventory could not be read", nil, cause)
}

var errManifestMismatch = errors.New("not the attached dataset")

// errUnknownProviderSchema marks a refusal of a Bucket whose stored provider
// this binary does not know (source.schema == ""), which listEntries and
// getUsage answer as INVALID_REQUEST rather than INVENTORY_NOT_USABLE
// (api/v1/spec/api/refreshPath-buckets.md#what-the-lister-does-not-read).
var errUnknownProviderSchema = errors.New("unknown bucket provider")

var errManifestPermission = errors.New("permission denied reading the listing manifest")

func refuseManifestMismatch(actual, recorded string) error {
	return refuseInventory("%w: manifest SHA-256 %s, attached %s", errManifestMismatch, actual, recorded)
}

// errDatasetMissing is the failure to open a dataset whose directory or
// manifest does not exist.
var errDatasetMissing = errors.New("the dataset's directory or manifest does not exist")

// missingDataset marks a failed open as errDatasetMissing when the
// directory does not exist or the reader found no manifest in it. A missing
// part is not a missing dataset.
func missingDataset(err error) error {
	var refusal *seekparquet.RefusalError
	noManifest := errors.As(err, &refusal) && refusal.Code == seekparquet.CodeNoManifest
	if noManifest || errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", errDatasetMissing, err)
	}
	return err
}

// invalidSwathDataset is the invalid-inventory error of an attachment or an
// import, with the reader's reason when cause refuses the dataset or uses a
// feature the reader does not read. A dataset whose directory or manifest
// is missing keeps fs.ErrNotExist as its cause, which marks a recorded
// result's artifact deleted; a missing part does not. Every refusal carries
// a reason.
func invalidSwathDataset(cause error) error {
	if errors.Is(cause, errDatasetMissing) {
		return apierr.Wrap(apierr.CodeInvalidRequest, "Swath inventory is invalid", map[string]any{"reasons": []string{errDatasetMissing.Error()}}, fs.ErrNotExist)
	}
	if unsupported, ok := unsupportedFeature(cause); ok {
		return apierr.New(apierr.CodeInvalidRequest, "Swath inventory uses a feature this reader does not support", map[string]any{"reasons": []string{unsupported.Error()}})
	}
	if invalidInventory(cause) {
		return apierr.New(apierr.CodeInvalidRequest, "Swath inventory is invalid", map[string]any{"reasons": []string{cause.Error()}})
	}
	return apierr.New(apierr.CodeInvalidRequest, "Swath inventory is invalid", map[string]any{"reasons": []string{"the location could not be read as a Swath dataset"}})
}

// refusedInventoryHandle is the error of a Bucket whose attached inventory
// is refused when it is opened or read again: a handle that predates the
// current reader, or a dataset that changed or no longer passes admission.
// No old record is parsed or migrated; attaching a swath dataset again
// replaces the handle.
func refusedInventoryHandle(cause error) error {
	return apierr.Wrap(apierr.CodeInvalidRequest, "attached Swath inventory is refused; re-attach a Swath dataset", nil, cause)
}

// unsupportedFeature returns the reader's error when cause is a valid
// dataset using a feature the reader does not read, such as a codec or an
// encoding. Its message names the feature and the part, nothing of the
// location or the credentials.
func unsupportedFeature(cause error) (*seekparquet.UnsupportedError, bool) {
	var unsupported *seekparquet.UnsupportedError
	ok := errors.As(cause, &unsupported)
	return unsupported, ok
}

// unsupportedInventoryHandle is the error of a Bucket whose attached
// inventory uses a feature the reader does not read, when it is opened or
// read again. Neither retrying nor attaching the same dataset again helps.
func unsupportedInventoryHandle(unsupported *seekparquet.UnsupportedError) error {
	return apierr.New(apierr.CodeUnavailable, "attached Swath inventory uses a feature this reader does not support: "+unsupported.Error(), nil)
}
