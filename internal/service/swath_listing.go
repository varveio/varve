// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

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
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathremote"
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
// publication time and the SHA-256 of its manifest bytes.
type swathListing struct {
	dataset   *reader.Dataset
	objects   *swathremote.ObjectSource
	folder    *importFolder
	published time.Time
	manifest  string

	// partsIndexMemory is the key indexes an import's checks of a remote
	// listing's parts may keep together (checkRemoteParts); zero is
	// importIndexCeiling.
	partsIndexMemory int64

	// parsed guards metadata, the dataset's metadata as Metadata first
	// read it.
	parsed   sync.Once
	metadata reader.Metadata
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

// openSwathListing admits the dataset at a local directory or remote location
// for an attachment or an import as source's inventory and reports every
// failure, other than cancellation, as an invalid inventory. Its schema and
// manifest are checked first, so a versions listing or another resource's
// listing is refused by name before any part is read. Every part is then
// checked (reader.Dataset.CheckSchema), which opens each one through the
// remote source, so its snapshot holds the manifest and every part before a
// handle records it.
func openSwathListing(ctx context.Context, location string, source inventorySource) (*swathListing, error) {
	return admitSwathListing(ctx, location, nil, source, source.acceptWhole)
}

// admitSwathListing opens the dataset at location and admits it when its
// schema is source's, accept passes its manifest, and every part checks
// against the schema. When snapshot holds a remote dataset's recorded pins,
// every read goes through them.
func admitSwathListing(ctx context.Context, location string, snapshot []byte, source inventorySource, accept func(reader.Metadata) error) (*swathListing, error) {
	listing, err := checkSwathListing(ctx, location, snapshot, source, accept)
	var portable *apierr.Error
	if errors.As(err, &portable) {
		return nil, portable
	}
	if err != nil {
		return nil, swathOpenError(ctx, err)
	}
	return listing, nil
}

func checkSwathListing(ctx context.Context, location string, snapshot []byte, source inventorySource, accept func(reader.Metadata) error) (*swathListing, error) {
	listing, err := openDataset(ctx, location, snapshot, nil)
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

	listing.published = metadata.PublishedAt.UTC()
	listing.manifest = manifestSHA256(metadata)
	return listing, nil
}

// reopenSwathListing opens an attached inventory again for its handle, at
// the version it records (openRecordedDataset), without hashing parts: a
// remote dataset through a source restored from the recorded pins, which
// refuses any file whose stored version changed. The opening refuses a
// manifest that is not the handle's; the dataset must still agree with the
// recorded scope and source, and its publication time must be the handle's,
// so a local directory replaced since it was attached is refused rather
// than served under the old handle.
// A snapshot of another encoding is refused with objfile.ErrInvalidSnapshot
// and is never re-pinned. Every part's footer is then checked, as at
// admission, but for a dataset whose parts are already proven
// (checkOpenedParts). A remote dataset keeps the bytes it reads in cache,
// which may be nil.
func reopenSwathListing(ctx context.Context, handle storage.InventoryHandleRecord, source inventorySource, cache *objfile.ByteCache) (*swathListing, error) {
	return reopenSwathListingWith(ctx, handle, source, cache, recordedReads())
}

// reopenSwathListingWith is reopenSwathListing read as reads says.
func reopenSwathListingWith(ctx context.Context, handle storage.InventoryHandleRecord, source inventorySource, cache *objfile.ByteCache, reads datasetReads) (*swathListing, error) {
	if err := checkHandleShape(handle); err != nil {
		return nil, err
	}
	listing, err := openRecordedDatasetWith(ctx, handle, cache, reads)
	if err != nil {
		return nil, err
	}

	metadata := listing.Metadata()
	err = source.acceptRecordedScope(metadata, handle.ScopePrefix)
	switch {
	case metadata.SchemaID != source.schema:
		err = refuseInventory("schema %s, expected %s", metadata.SchemaID, source.schema)
	case err != nil:
	case !metadata.PublishedAt.Equal(handle.PublishedAt):
		err = refuseInventory("not the attached dataset: published_at %s, attached %s", metadata.PublishedAt.UTC().Format(time.RFC3339Nano), handle.PublishedAt.UTC().Format(time.RFC3339Nano))
	default:
		err = checkOpenedParts(ctx, listing, handle)
	}
	if err != nil {
		return nil, errors.Join(err, listing.Close())
	}

	listing.published = handle.PublishedAt
	listing.manifest = handle.ManifestSHA256
	return listing, nil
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
	return remoteLocation(handle.Location) && len(handle.Snapshot) != 0
}

// writtenVersion reports whether metadata, of the dataset opened for
// handle, is a version a refresh of a folder or prefix wrote into a
// managed inventory on this machine. Its opening verified the manifest's
// bytes against the digest the record holds and its lineage from the
// listing's manifest.json (reader.OpenSnapshot), and that manifest names
// only files proven before it was recorded: the listing's parts, each
// checked against the schema when the listing was admitted
// (checkSwathListing), and one file for each refresh, which swath wrote in
// the listing's schema and whose footer, stamps and columns SeekParquet
// checked against a part the version keeps before it named the file
// (Dataset.ReplaceSpans).
func writtenVersion(handle storage.InventoryHandleRecord, metadata reader.Metadata) bool {
	return handle.Managed && !remoteLocation(handle.Location) && metadata.InitialManifestSHA256 != nil
}

// recordedLimits are the reader's limits on a recorded dataset, opened
// again to be read (openDataset, openFolderVersion): its defaults. Tests
// can substitute them.
var recordedLimits = seekparquet.Limits{}

// datasetReads say how a recorded dataset opened again is read: with the
// reader's limits, and a remote one with at most storeReads requests of
// its store in flight, 0 for swathremote's default.
type datasetReads struct {
	limits     seekparquet.Limits
	storeReads int
}

// recordedReads are the datasetReads of any server: recordedLimits.
func recordedReads() datasetReads {
	return datasetReads{limits: recordedLimits}
}

// openDataset opens the dataset at location, reading only its manifest: a
// local directory through the folder an import opens (openImportFolder),
// which refuses a link anywhere in location, or a remote dataset through a
// source that pins each file it opens, restored from snapshot when one is
// given, and keeps the bytes it reads in cache, which may be nil. It reads
// with recordedLimits.
func openDataset(ctx context.Context, location string, snapshot []byte, cache *objfile.ByteCache) (*swathListing, error) {
	return openDatasetWith(ctx, location, snapshot, cache, recordedReads())
}

// openDatasetWith is openDataset read as reads says.
func openDatasetWith(ctx context.Context, location string, snapshot []byte, cache *objfile.ByteCache, reads datasetReads) (*swathListing, error) {
	if !remoteLocation(location) {
		return openLocalDataset(ctx, location, reads.limits)
	}

	return openRemoteDatasetWith(ctx, location, snapshot, cache, seekparquet.OpenOptions{ManifestPath: seekparquet.ManifestName, Limits: reads.limits}, reads.storeReads)
}

// openLocalDataset opens the dataset in the folder at location with the
// reader's limits, which the listing closes after its dataset; an error
// closes the folder.
func openLocalDataset(ctx context.Context, location string, limits seekparquet.Limits) (*swathListing, error) {
	folder, err := openImportFolder(ctx, location)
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
func openRemoteDataset(ctx context.Context, location string, snapshot []byte, cache *objfile.ByteCache, options seekparquet.OpenOptions) (*swathListing, error) {
	return openRemoteDatasetWith(ctx, location, snapshot, cache, options, 0)
}

// openRemoteDatasetWith is openRemoteDataset with at most storeReads
// requests of the store in flight (openRemoteObjects).
func openRemoteDatasetWith(ctx context.Context, location string, snapshot []byte, cache *objfile.ByteCache, options seekparquet.OpenOptions, storeReads int) (*swathListing, error) {
	objects, err := openRemoteObjects(ctx, location, snapshot, cache, storeReads)
	if err != nil {
		return nil, err
	}
	dataset, err := reader.Open(ctx, objects, options)
	if err != nil {
		return nil, errors.Join(missingDataset(err), objects.Close())
	}
	return &swathListing{dataset: dataset, objects: objects}, nil
}

// openRemoteObjects opens the objects of the remote dataset at location
// through its recorded pins, signed or not as ctx says, a signed source
// with at most storeReads requests in flight (0 for swathremote's
// default).
func openRemoteObjects(ctx context.Context, location string, snapshot []byte, cache *objfile.ByteCache, storeReads int) (*swathremote.ObjectSource, error) {
	if storage.UnsignedInventoryRead(ctx) {
		return swathremote.OpenAnonymousObjects(ctx, location, snapshot, cache)
	}
	return swathremote.OpenObjectsWith(ctx, location, snapshot, cache, storeReads)
}

// recheckPinnedManifest proves the manifest of the remote dataset handle
// names is still the pinned one, without reading it.
func recheckPinnedManifest(ctx context.Context, handle storage.InventoryHandleRecord) error {
	objects, err := openRemoteObjects(ctx, handle.Location, handle.Snapshot, nil, 0)
	if err != nil {
		return err
	}
	manifest, err := objects.Open(ctx, seekparquet.ManifestName)
	if err != nil {
		return errors.Join(missingDataset(err), objects.Close())
	}
	return errors.Join(manifest.Close(), objects.Close())
}

// manifestSHA256 is the hex SHA-256 of the manifest bytes the reader read.
func manifestSHA256(metadata reader.Metadata) string {
	sum := sha256.Sum256(metadata.Manifest.Manifest)
	return hex.EncodeToString(sum[:])
}

// checkHandleShape refuses a handle whose shape does not match its
// location: a remote handle without pins, a local one with pins or a
// relative path, or a manifest hash that is not a SHA-256.
func checkHandleShape(handle storage.InventoryHandleRecord) error {
	remote := remoteLocation(handle.Location)
	sum, err := hex.DecodeString(handle.ManifestSHA256)
	switch {
	case err != nil || len(sum) != sha256.Size,
		remote && len(handle.Snapshot) == 0,
		!remote && (len(handle.Snapshot) != 0 || !filepath.IsAbs(handle.Location)):
		return errInvalidBrowseInventory
	}
	return nil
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
	err := listing.dataset.Close()
	if listing.objects != nil {
		err = errors.Join(err, listing.objects.Close())
	}
	if listing.folder != nil {
		err = errors.Join(err, listing.folder.Close())
	}
	return err
}

func remoteLocation(location string) bool {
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
