// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// ErrNotAListing reports that no listing can be read at a location: no
// manifest there, a manifest or a file it names that fails the lister's
// own checks, or one that cannot be reached. A ListingReader returns it
// for every failure but cancellation and ErrIndexLimit, and carries no
// cause, so nothing the listing or the store said reaches an answer.
var ErrNotAListing = errors.New("no listing can be read at the location")

// ErrIndexLimit reports a listing whose key indexes need more memory than
// a read of it keeps: no fault of the listing, but more of it than the
// reader holds at once. A ListingReader returns it in place of
// ErrNotAListing, and a reader of a recorded inventory marks a failure
// with it.
var ErrIndexLimit = errors.New("the listing's key indexes need more memory than a read keeps")

// ImportedListing is what a ListingReader read of the listing at a
// location. Every member comes from a listing someone else wrote; the
// reader has only checked that it is a listing it can read whole.
type ImportedListing struct {
	// VolumeID is the observed volume identity, or nil when unavailable.
	VolumeID *VolumeID

	// UnreadEntriesOnly counts unread entries when they alone truncated coverage.
	UnreadEntriesOnly *int64

	// ManifestSHA256 is the hex SHA-256 of the manifest's bytes.
	ManifestSHA256 string

	// Snapshot pins the objects of a listing in an object store to the
	// versions read; nil for a listing in a folder.
	Snapshot []byte

	// OfStorage is true when the listing says enough to settle that it is
	// of the storage the reader was given: its provider, the scope in which
	// that provider keeps names unique, and its name; or a Filesystem's
	// root. A listing of an S3 bucket that records no scope is of the
	// Bucket by its provider and name alone, and StorageMatch says so.
	OfStorage bool

	// StorageMatch is how a listing that is OfStorage was found to be:
	// empty when it settles the storage's whole identity.
	StorageMatch InventoryStorageMatch

	// Whole is true when the listing is of the whole storage, not of one
	// prefix or folder.
	Whole bool

	// ScopePrefix is the admitted folder or key prefix of a scoped listing.
	ScopePrefix string

	// NotOneFilesystem is true for a listing of part of a Filesystem
	// refused only because it was not kept to one filesystem: a listing of
	// the same folder that was would be admitted.
	NotOneFilesystem bool

	// ListingStartedAt and ListingFinishedAt are when the listing began
	// and ended, nil when the manifest does not say.
	ListingStartedAt  *time.Time
	ListingFinishedAt *time.Time

	// Full is true when the listing reached the end of the storage, read
	// every entry, filtered nothing, and every entry it holds was counted.
	Full bool

	// FileCount, SizeBytes and AllocatedBytes are the figures of the whole
	// listing: its files and objects, a hard-linked file once, the sum of
	// their lengths and their space on disk that the listing records, nil
	// where it records none (reconcile.Known). LeftOut counts what the two
	// sums leave out.
	FileCount      int64
	SizeBytes      *int64
	AllocatedBytes *int64
	LeftOut
}

// ListingReader reads the listing at a location, for the storage that
// binding names. It reads and never writes.
type ListingReader interface {
	ReadListing(ctx context.Context, location string, binding RefreshBinding) (ImportedListing, error)
}

// ExternalInventory is the row an import records: a completed external
// inventory of StorageID.
type ExternalInventory struct {
	ID           extid.Payload
	StorageID    extid.StorageID
	Location     string
	ImportedAt   time.Time
	Snapshot     []byte
	StorageMatch InventoryStorageMatch
	ScopePrefix  string // Empty for a listing of the whole storage.
	Result       InventoryResult
}

// InventoryImportStore is the record an import reads and writes.
type InventoryImportStore interface {
	// InventoryAttachmentBinding is the storage an imported listing must
	// be of; ErrStorageNotFound when the record has none.
	InventoryAttachmentBinding(ctx context.Context, id extid.StorageID) (RefreshBinding, error)

	// FindExternalInventory is the inventory of the storage recorded from
	// location with the manifest manifestSHA256, and whether there is one.
	FindExternalInventory(ctx context.Context, id extid.StorageID, location, manifestSHA256 string) (InventoryRecord, bool, error)

	// InsertExternalInventory records row in one transaction, which holds
	// that row alone. When the storage records that listing already, it
	// writes nothing and returns the recorded one with false.
	InsertExternalInventory(ctx context.Context, row ExternalInventory) (InventoryRecord, bool, error)

	// UsableInventory reads an inventory as putting it in use reads it;
	// ErrInventoryNotFound when the record has none.
	UsableInventory(ctx context.Context, id extid.Payload) (UsableInventory, error)

	// PutInventoryInUse puts a prepared inventory in use automatically, in
	// one transaction that records a refusal as its use_error.
	PutInventoryInUse(ctx context.Context, use InventoryUse, now time.Time) (InventoryUseResult, error)

	// RecordInventoryUseRefusal records why the inventory was not put in
	// use, when that was refused before its transaction.
	RecordInventoryUseRefusal(ctx context.Context, inventory extid.Payload, refusal InventoryError) error
}

// InventoryImportRequest is a listing to attach to a storage. Use asks
// for the inventory to be put in use once it is recorded.
// ExpectedManifestSHA256, when not empty, is the hex digest the listing's
// manifest must have.
type InventoryImportRequest struct {
	Location               string
	Use                    bool
	ExpectedManifestSHA256 string
}

// InventoryImporter records listings made elsewhere as external
// inventories (importInventory).
type InventoryImporter struct {
	store    InventoryImportStore
	listings ListingReader

	// refresher reads an imported listing to put it in use.
	refresher *Refresher

	// varveInventories is the folder inventories of Varve's record, where
	// nothing is external.
	varveInventories string

	now    func() time.Time
	random io.Reader
}

// NewInventoryImporter returns the import over store, reading listings
// with listings, and with refresher those it puts in use.
// varveInventories is the absolute folder that holds the inventories of
// Varve's record. A nil now is time.Now, and a nil random crypto/rand's.
func NewInventoryImporter(store InventoryImportStore, listings ListingReader, refresher *Refresher, varveInventories string, now func() time.Time, random io.Reader) *InventoryImporter {
	if now == nil {
		now = time.Now
	}
	if random == nil {
		random = rand.Reader
	}

	return &InventoryImporter{store: store, listings: listings, refresher: refresher, varveInventories: varveInventories, now: now, random: random}
}

// InvalidInventoryReason is why a listing is not an inventory of a
// storage: the contract's reasons of INVALID_INVENTORY.
type InvalidInventoryReason string

// The reasons, in the order the checks are made.
const (
	InventoryInVarveStore   InvalidInventoryReason = "in_varve_store"
	InventoryNotAListing    InvalidInventoryReason = "not_a_listing"
	InventoryIndexLimit     InvalidInventoryReason = "index_too_large"
	InventoryDigestMismatch InvalidInventoryReason = "digest_mismatch"
	InventoryOtherStorage   InvalidInventoryReason = "other_storage"
	InventoryScoped         InvalidInventoryReason = "scoped"
	InventoryEndsInFuture   InvalidInventoryReason = "ends_in_future"
)

// futureAllowance is how far after the server's clock a listing may say it
// began or ended, for a clock that runs ahead where the listing was made.
const futureAllowance = 5 * time.Minute

// contractTime is the form the contract writes every time in (*Times*).
const contractTime = "2006-01-02T15:04:05.000000000Z"

const codeInvalidInventory = apierr.CodeInvalidInventory

// invalidInventoryMessages are the fixed messages of each reason, each
// naming the location by its one %s.
var invalidInventoryMessages = map[InvalidInventoryReason]string{
	InventoryInVarveStore:   "%s is in the inventories folder of Varve's record, whose listings are never external",
	InventoryNotAListing:    "no listing that Varve can read is at %s",
	InventoryIndexLimit:     "the key indexes of the listing at %s need more memory than an import keeps",
	InventoryDigestMismatch: "the manifest of the listing at %s does not have the expected digest",
	InventoryOtherStorage:   "the listing at %s is not of this storage",
	InventoryScoped:         "the listing at %s is of part of the storage, not of the whole of it",
}

// Import records the listing at request.Location as an external inventory
// of the storage id, and reports whether this call recorded it. The checks
// are the contract's, in its order: the storage, the form of the location,
// then the listing itself (InvalidInventoryReason). Only then is the
// listing looked up as a repeat. A refusal records nothing.
//
// With Use, the inventory recorded, or found recorded, is then put in use
// (putInUse). A refusal of that leaves the import standing: the inventory
// is answered not in use, with its use_error.
func (importer *InventoryImporter) Import(ctx context.Context, id extid.StorageID, request InventoryImportRequest) (InventoryRecord, bool, error) {
	binding, err := importer.store.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return InventoryRecord{}, false, err
	}
	location, err := ImportLocation(request.Location)
	if err != nil {
		return InventoryRecord{}, false, err
	}

	shown := shownLocation(request.Location, location)
	listing, err := importer.checkListing(ctx, id, location, shown, binding, request.ExpectedManifestSHA256)
	if err != nil {
		return InventoryRecord{}, false, err
	}

	recorded, found, err := importer.store.FindExternalInventory(ctx, id, location, listing.ManifestSHA256)
	if err != nil {
		return InventoryRecord{}, false, err
	}
	created := false
	if !found {
		if recorded, created, err = importer.record(ctx, id, location, listing); err != nil {
			return InventoryRecord{}, false, err
		}
	}
	if !request.Use {
		return recorded, created, nil
	}

	used, err := importer.putInUse(ctx, id, recorded)
	return used, created, err
}

// putInUse puts the imported inventory recorded in use, as updateStorage
// with its inventory_id would, and answers it as the record then holds
// it. One in use already is answered as it is. A refusal is recorded as
// its use_error and is no failure of the import.
func (importer *InventoryImporter) putInUse(ctx context.Context, id extid.StorageID, recorded InventoryRecord) (InventoryRecord, error) {
	if recorded.InUse || recorded.Location == nil {
		return recorded, nil
	}

	usable, err := importer.store.UsableInventory(ctx, recorded.ID)
	if err != nil {
		return InventoryRecord{}, err
	}
	if usable.Record.ScopePrefix != nil {
		selected, found, err := importer.refresher.repository.InventoryInUse(ctx, id)
		if err != nil {
			return InventoryRecord{}, err
		}
		if found && (selected.Handle == nil || selected.Handle.ScopePrefix == "") {
			return usable.Record, nil
		}
	}
	if !usable.Record.InUse {
		if err := importer.use(ctx, id, usable); err != nil {
			return InventoryRecord{}, err
		}
	}

	stored, err := importer.store.UsableInventory(ctx, recorded.ID)
	return stored.Record, err
}

// use puts usable in use for the storage id, recording a refusal as its
// use_error.
func (importer *InventoryImporter) use(ctx context.Context, id extid.StorageID, usable UsableInventory) error {
	err := CheckUsable(id, usable.Record)
	var use InventoryUse
	if err == nil {
		use, err = importer.refresher.PrepareInventoryUse(ctx, usable, *usable.Record.Location)
	}
	if refusal, refused := UseRefusal(err); refused {
		return importer.store.RecordInventoryUseRefusal(ctx, usable.Record.ID, refusal)
	}
	if err != nil {
		return err
	}

	_, err = importer.store.PutInventoryInUse(ctx, use, Instant(importer.now()))
	return err
}

// checkListing reads the listing at the canonical location and refuses it
// by the first reason that holds, naming the location as shown.
func (importer *InventoryImporter) checkListing(ctx context.Context, id extid.StorageID, location, shown string, binding RefreshBinding, expected string) (ImportedListing, error) {
	if importer.inVarveStore(location) {
		return ImportedListing{}, invalidInventory(id, shown, InventoryInVarveStore)
	}

	listing, err := importer.listings.ReadListing(ctx, location, binding)
	switch {
	case errors.Is(err, ErrNotAListing):
		return ImportedListing{}, invalidInventory(id, shown, InventoryNotAListing)
	case errors.Is(err, ErrIndexLimit):
		return ImportedListing{}, invalidInventory(id, shown, InventoryIndexLimit)
	case err != nil:
		return ImportedListing{}, err
	}
	listing.ListingStartedAt, listing.ListingFinishedAt = InstantPtr(listing.ListingStartedAt), InstantPtr(listing.ListingFinishedAt)

	switch {
	case listing.ListingStartedAt == nil || listing.ListingFinishedAt == nil || !validSHA256(listing.ManifestSHA256):
		return ImportedListing{}, invalidInventory(id, shown, InventoryNotAListing)
	case expected != "" && expected != listing.ManifestSHA256:
		return ImportedListing{}, invalidInventory(id, shown, InventoryDigestMismatch)
	case !listing.OfStorage:
		return ImportedListing{}, invalidInventory(id, shown, InventoryOtherStorage)
	case !listing.Whole && listing.ScopePrefix == "":
		return ImportedListing{}, scopedInventory(id, shown, listing.NotOneFilesystem)
	}

	if err := importer.checkNotInFuture(id, shown, listing); err != nil {
		return ImportedListing{}, err
	}
	return listing, nil
}

// checkNotInFuture refuses a listing that says it ended, or else began,
// more than futureAllowance after the server's clock (ends_in_future). The
// time is not moved back to now: an observation is never given a time
// that has not come, nor one that would keep every later reading out.
func (importer *InventoryImporter) checkNotInFuture(id extid.StorageID, shown string, listing ImportedListing) error {
	latest := Instant(importer.now()).Add(futureAllowance)

	var said string
	switch {
	case listing.ListingFinishedAt.After(latest):
		said = "ended at " + listing.ListingFinishedAt.UTC().Format(contractTime)
	case listing.ListingStartedAt.After(latest):
		said = "began at " + listing.ListingStartedAt.UTC().Format(contractTime)
	default:
		return nil
	}

	return refusedInventory(id, shown, InventoryEndsInFuture, "the listing says it "+said+", later than now")
}

// record writes the new external inventory.
func (importer *InventoryImporter) record(ctx context.Context, id extid.StorageID, location string, listing ImportedListing) (InventoryRecord, bool, error) {
	now := Instant(importer.now())
	inventoryID, err := extid.NewPayload(now, importer.random)
	if err != nil {
		return InventoryRecord{}, false, err
	}

	coverage := InventoryCoverageTruncated
	if listing.Full {
		coverage = InventoryCoverageFull
	}
	fileCount := listing.FileCount

	return importer.store.InsertExternalInventory(ctx, ExternalInventory{
		ID:           inventoryID,
		StorageID:    id,
		Location:     location,
		ImportedAt:   now,
		Snapshot:     listing.Snapshot,
		StorageMatch: listing.StorageMatch,
		ScopePrefix:  listing.ScopePrefix,
		Result: InventoryResult{
			Coverage:          coverage,
			UnreadEntriesOnly: listing.UnreadEntriesOnly,
			FileCount:         &fileCount,
			SizeBytes:         listing.SizeBytes,
			AllocatedBytes:    listing.AllocatedBytes,
			LeftOut:           listing.LeftOut,
			ListingStartedAt:  listing.ListingStartedAt,
			ListingFinishedAt: *listing.ListingFinishedAt,
			ManifestSHA256:    listing.ManifestSHA256,
		},
	})
}

// inVarveStore reports whether location is at or under the inventories
// folder of Varve's record, as it is spelled, as the folder it reaches
// through a symbolic link is, or as the disk identifies the folders it
// passes through: each way the listing there is Varve's own. A location
// in an object store never is.
func (importer *InventoryImporter) inVarveStore(location string) bool {
	if !filepath.IsAbs(location) || importer.varveInventories == "" {
		return false
	}
	if within(importer.varveInventories, location) {
		return true
	}

	store, err := filepath.EvalSymlinks(importer.varveInventories)
	if err != nil {
		store = importer.varveInventories
	}
	reached, err := filepath.EvalSymlinks(location)
	if err != nil {
		return false
	}
	return within(store, reached) || aliasOfStore(store, reached, os.Stat)
}

// storeDepth is how far below the store a managed listing's folder is:
// inventories/<storage>/<inventory>.
const storeDepth = 2

// aliasOfStore reports whether path, or a folder on the way to it, is by
// the disk's identity (os.SameFile) the store or one of its folders down
// to the managed listings' own. That catches a name no symbolic link
// explains: another letter case on a disk that ignores case, or a bind
// mount of the store or of any folder in it. stat is os.Stat but in a
// test.
func aliasOfStore(store, path string, stat func(string) (fs.FileInfo, error)) bool {
	own := storeFolders(store, storeDepth, stat)
	if len(own) == 0 {
		return false
	}

	for {
		if info, err := stat(path); err == nil && sameAsAny(own, info) {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

// sameAsAny reports whether info is the same file as one of folders.
func sameAsAny(folders []fs.FileInfo, info fs.FileInfo) bool {
	return slices.ContainsFunc(folders, func(folder fs.FileInfo) bool {
		return os.SameFile(folder, info)
	})
}

// storeFolders is the identity of folder and of each folder below it to
// depth levels, following no symbolic link. A folder that cannot be read
// adds only itself.
func storeFolders(folder string, depth int, stat func(string) (fs.FileInfo, error)) []fs.FileInfo {
	info, err := stat(folder)
	if err != nil || !info.IsDir() {
		return nil
	}
	own := []fs.FileInfo{info}
	if depth == 0 {
		return own
	}

	entries, err := os.ReadDir(folder)
	if err != nil {
		return own
	}
	for _, entry := range entries {
		if entry.IsDir() {
			own = append(own, storeFolders(filepath.Join(folder, entry.Name()), depth-1, stat)...)
		}
	}
	return own
}

// within reports whether path is root or under it, by components.
func within(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// ImportLocation is the one form a location of importInventory is stored
// and compared in: an absolute path with ".", "..", empty components and a
// separator at its end removed as text, no symbolic link followed; or an
// s3://, gs:// or az:// URI with its scheme, bucket (for az://, storage
// account and container) and key prefix as given and one "/" added at the
// end of a prefix that is not empty and lacks one. Any other form is
// INVALID_REQUEST with the field location; a URI with a query, a fragment
// or a credential in its authority is refused by a message that echoes
// none of it, before anything is opened, so a secret such as a SAS token
// never reaches an answer or the record.
func ImportLocation(location string) (string, error) {
	if filepath.IsAbs(location) {
		return filepath.Clean(location), nil
	}

	scheme, rest, found := strings.Cut(location, "://")
	if !found || scheme != "s3" && scheme != "gs" && scheme != "az" {
		return "", invalidLocation("is not an absolute path or an s3://, gs:// or az:// URI")
	}
	bucket, prefix, _ := strings.Cut(rest, "/")
	if strings.ContainsAny(rest, "?#") || strings.ContainsAny(bucket, "@:") {
		return "", invalidLocation("has a query, a fragment or a credential")
	}
	if bucket == "" {
		return "", invalidLocation("names no bucket")
	}
	if scheme == "az" {
		container, below, _ := strings.Cut(prefix, "/")
		if container == "" {
			return "", invalidLocation("names no container")
		}
		bucket, prefix = bucket+"/"+container, below
	}
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}

	return scheme + "://" + bucket + "/" + prefix, nil
}

func invalidLocation(problem string) error {
	return apierr.New(apierr.CodeInvalidRequest, `"location" `+problem, map[string]any{"field": "location"})
}

// shownLocation is how the message of a refusal names the location given,
// whose canonical form is canonical: canonical itself, or "the location"
// when the location as given may carry a query, a fragment or a
// credential, which a message never echoes. That is decided from the
// spelling given, before cleaning: a "?" or "#" anywhere, since a path
// can be a file:// URI made a path (file:///listing?sig=token); and an
// "@" in a URI or in a path that begins with two slashes, as an API
// client may send a URI's authority (//user:password@host/listing). Any
// other "@" is part of an ordinary filename (/missing@2026) and is shown.
// The command line sends a typed URI cleaned and hides its location
// itself. details.location holds the location as shown too.
func shownLocation(given, canonical string) string {
	authority := strings.HasPrefix(given, "//") || strings.HasPrefix(given, `\\`) || strings.Contains(given, "://")
	if strings.ContainsAny(given, "?#") || authority && strings.Contains(given, "@") {
		return "the location"
	}
	return canonical
}

// invalidInventory is INVALID_INVENTORY for reason, with its fixed
// message naming the location as shown.
func invalidInventory(id extid.StorageID, shown string, reason InvalidInventoryReason) error {
	return refusedInventory(id, shown, reason, fmt.Sprintf(invalidInventoryMessages[reason], shown))
}

// refusedInventory is the INVALID_INVENTORY refusal for reason, in the
// words of message, with the location as shown in its details.
func refusedInventory(id extid.StorageID, shown string, reason InvalidInventoryReason, message string) error {
	return apierr.New(codeInvalidInventory, message, inventoryRefusalDetails(id, shown, reason))
}

// scopedInventory is the refusal of a listing of a part of the storage
// other than one recordable folder or key prefix (InventoryScoped); for
// one of part of a Filesystem that was not kept to one filesystem, its
// details' cause says so, which a new listing of the folder can mend.
func scopedInventory(id extid.StorageID, shown string, notOneFilesystem bool) error {
	details := inventoryRefusalDetails(id, shown, InventoryScoped)
	if notOneFilesystem {
		details["cause"] = UseRefusedNotOneFilesystem
	}
	return apierr.New(codeInvalidInventory, fmt.Sprintf(invalidInventoryMessages[InventoryScoped], shown), details)
}

func inventoryRefusalDetails(id extid.StorageID, shown string, reason InvalidInventoryReason) map[string]any {
	return map[string]any{
		"storage_id": id.String(),
		"location":   shown,
		"reason":     string(reason),
	}
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func validSHA256(value string) bool {
	return sha256Hex.MatchString(value)
}

// ManifestSHA256 is the hex SHA-256 a contract digest holds; false when
// digest is not in that form.
func ManifestSHA256(digest string) (string, bool) {
	hex, found := strings.CutPrefix(digest, "sha256:")
	if !found || !validSHA256(hex) {
		return "", false
	}
	return hex, true
}
