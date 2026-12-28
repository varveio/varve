// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// ErrNotAListing reports that no listing can be read at a location: no
// manifest there, or a manifest or a file it names that fails the lister's
// own checks. A ListingReader returns it for every failure but cancellation,
// ErrIndexLimit and a ListingRefusal. It carries no
// cause, so nothing the listing or the store said reaches an answer.
var ErrNotAListing = errors.New("no listing can be read at the location")

// ErrIndexLimit reports a listing whose key indexes need more memory than
// a read of it keeps: no fault of the listing, but more of it than the
// reader holds at once. A ListingReader returns it in place of
// ErrNotAListing, and a reader of a recorded inventory marks a failure
// with it.
var ErrIndexLimit = errors.New("the listing's key indexes need more memory than a read keeps")

// ListingRefusal is a ListingReader's refusal of a listing for Reason. Like
// ErrNotAListing it carries no cause.
type ListingRefusal struct {
	Reason InvalidInventoryReason

	// Part is the path of the part at fault, as the manifest gives it, or "".
	Part string
}

func (refusal *ListingRefusal) Error() string {
	return "the listing cannot be read: " + string(refusal.Reason)
}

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

	// Versions is true when the listing is of the versions of a bucket's objects.
	Versions bool

	// Files are the files the manifest names, each once, in its order. Only a
	// received listing has them.
	Files []ListedFile

	// StatedBytes is what the manifest and its files hold, by the sizes it gives.
	StatedBytes int64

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
	// Provenance classifies how the dataset was produced. When unset on a
	// synthetic struct value, ReportFormat distinguishes a store report from
	// a direct listing.
	Provenance ProvenanceKind
	// TimeBasis classifies who vouches for ListingStartedAt and
	// ListingFinishedAt.
	TimeBasis TimeBasis
	// ReportFormat is InventoryResult.ReportFormat (non-empty only for a
	// store report).
	ReportFormat string
	// HierarchicalNamespace is InventoryResult.HierarchicalNamespace.
	HierarchicalNamespace *bool

	// PublishedAt is when the listing was published, nil when the manifest does
	// not say. A refresh gives what it observes that time.
	PublishedAt *time.Time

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

// ListedFile is a file that a manifest names, with its size and hex SHA-256.
type ListedFile struct {
	Path   string
	Bytes  int64
	SHA256 string
}

// ManifestCheck judges a listing by its manifest alone, the figures left unset.
// Of a manifest that is not one Varve takes, only ManifestSHA256 is set. Its
// error refuses the listing.
type ManifestCheck func(manifest ImportedListing) error

// ListingReader reads the listing at a location, for the storage that
// binding names. It reads and never writes.
type ListingReader interface {
	// ReadListing calls check before it opens any part, and returns check's error
	// as it is. The rows can still show the listing to be of another storage or of
	// a part, so the caller checks the listing returned again.
	ReadListing(ctx context.Context, location string, binding RefreshBinding, check ManifestCheck) (ImportedListing, error)
}

// ExternalInventory is the row of a listing the server did not make: a
// completed inventory of StorageID, committed with Result.ManifestSHA256.
type ExternalInventory struct {
	ID           extid.Payload
	StorageID    extid.StorageID
	Location     string
	ImportedAt   time.Time
	Snapshot     []byte
	StorageMatch InventoryStorageMatch
	ScopePrefix  string // Empty for a listing of the whole storage.
	Result       InventoryResult

	// UseError is what the inventory is recorded with as its use_error:
	// use_not_finished when it is to be put in use next, else nil.
	UseError *InventoryError

	// Origin, CommitKey and ImportedFrom are of a received inventory alone. Origin
	// is OriginClient or OriginImported.
	Origin       InventoryOrigin
	CommitKey    string
	ImportedFrom string
}

// InventoryImportStore is the record an import reads and writes.
type InventoryImportStore interface {
	// InventoryAttachmentBinding is the storage an imported listing must
	// be of; ErrStorageNotFound when the record has none.
	InventoryAttachmentBinding(ctx context.Context, id extid.StorageID) (RefreshBinding, error)

	// FindExternalInventory is the inventory of the storage recorded from
	// location with the manifest manifestSHA256, and whether there is one.
	// It first refuses a digest that CheckManifestSHA256 refuses.
	FindExternalInventory(ctx context.Context, id extid.StorageID, location, manifestSHA256 string) (InventoryRecord, bool, error)

	// InsertExternalInventory records row, of the origin imported, alone in one
	// transaction, or ErrStorageNotFound. When the storage records that listing
	// already, it writes nothing and returns the recorded one with false. It first
	// refuses a row that ExternalInventory.Check refuses. The error of ctx, with
	// no apierr.Error, says what InventoryReceiveStore.InsertReceivedInventory's
	// does.
	InsertExternalInventory(ctx context.Context, row ExternalInventory) (InventoryRecord, bool, error)

	// UsableInventory reads an inventory as putting it in use reads it;
	// ErrInventoryNotFound when the record has none.
	UsableInventory(ctx context.Context, id extid.Payload) (UsableInventory, error)

	// InventoryInUse reads the inventory currently in use for id, if any.
	InventoryInUse(ctx context.Context, id extid.StorageID) (InventoryInUse, bool, error)

	// PutInventoryInUse puts a prepared inventory in use automatically, in
	// one transaction that clears its use_error, or records a refusal as it. An
	// imported inventory that leaves the one in use as it is (ImportKeepsInUse) is
	// passed over, with Changed false and no Refusal. Nothing is then written, but
	// a use_error of use_not_finished is cleared. A use prepared at an older
	// manifest of an inventory that is not in use is ErrSelectionChanged, and
	// writes nothing.
	PutInventoryInUse(ctx context.Context, use InventoryUse, now time.Time) (InventoryUseResult, error)

	// RecordInventoryUseRefusal records why the inventory was not put in
	// use, when that was refused before its transaction. An inventory that
	// PutInventoryInUse would pass over is passed over, and no refusal recorded.
	// For one that is gone it writes nothing and returns nil.
	RecordInventoryUseRefusal(ctx context.Context, inventory extid.Payload, refusal InventoryError) error
}

// InventoryUsePreparer reads a listing to prepare putting an inventory in use,
// and reports whether this host may read a named listing location.
type InventoryUsePreparer interface {
	PrepareInventoryUse(ctx context.Context, inventory UsableInventory, location string) (InventoryUse, error)
	Placement() Placement
	CheckListingRead(ctx context.Context, location string) error
}

var _ InventoryUsePreparer = (*Refresher)(nil)

// InventoryImporter checks listings that Varve did not make, and uses them.
type InventoryImporter struct {
	store    InventoryImportStore
	listings ListingReader

	// preparer reads an imported listing to put it in use.
	preparer InventoryUsePreparer

	now    func() time.Time
	random io.Reader
}

// NewInventoryImporter returns the importer over store, listings and preparer.
// A nil now is time.Now, and a nil random crypto/rand's.
func NewInventoryImporter(store InventoryImportStore, listings ListingReader, preparer InventoryUsePreparer, now func() time.Time, random io.Reader) *InventoryImporter {
	if now == nil {
		now = time.Now
	}
	if random == nil {
		random = rand.Reader
	}

	return &InventoryImporter{store: store, listings: listings, preparer: preparer, now: now, random: random}
}

// checkNamedLocation checks that canonical location is allowed by the
// preparer's placement rules and readable by this server.
func (importer *InventoryImporter) checkNamedLocation(ctx context.Context, location string) error {
	if err := importer.preparer.Placement().checkNamed(location); err != nil {
		return err
	}
	return importer.preparer.CheckListingRead(ctx, location)
}

// InvalidInventoryReason is why a listing is not an inventory of a
// storage: the contract's reasons of INVALID_INVENTORY.
type InvalidInventoryReason string

// The reasons, in the order they are first checked for.
const (
	InventoryLocationUnreadable InvalidInventoryReason = "location_unreadable"
	InventoryNotAListing        InvalidInventoryReason = "not_a_listing"
	InventoryNotRegularFile     InvalidInventoryReason = "not_a_regular_file"
	InventoryDigestMismatch     InvalidInventoryReason = "digest_mismatch"
	InventoryVersions           InvalidInventoryReason = "versions_unsupported"
	InventoryTooLarge           InvalidInventoryReason = "too_large"
	InventoryOtherStorage       InvalidInventoryReason = "other_storage"
	InventoryScoped             InvalidInventoryReason = "scoped"
	InventoryReportTimeMissing  InvalidInventoryReason = "report_time_missing"
	InventoryEndsInFuture       InvalidInventoryReason = "ends_in_future"
	InventoryPartMissing        InvalidInventoryReason = "part_missing"
	InventoryPartMismatch       InvalidInventoryReason = "part_mismatch"
	InventoryIndexLimit         InvalidInventoryReason = "index_too_large"
)

// futureAllowance is how far after the server's clock a listing may say it
// began or ended, for a clock that runs ahead where the listing was made. It
// is also how far after its end it may say it began.
const futureAllowance = 5 * time.Minute

// maxListingBytes is the most bytes a listing's manifest and parts hold.
const maxListingBytes = 64 << 30

// contractTime is the form the contract writes every time in (*Times*).
const contractTime = "2006-01-02T15:04:05.000000000Z"

const codeInvalidInventory = apierr.CodeInvalidInventory

// invalidInventoryMessages are the fixed messages of the reasons whose
// message is the listing's name (checkedListing) and these words.
var invalidInventoryMessages = map[InvalidInventoryReason]string{
	InventoryLocationUnreadable: "%s cannot be read",
	InventoryNotRegularFile:     "the manifest of %s is a link or not a regular file, or a folder on the way to it is a link",
	InventoryIndexLimit:         "the key indexes of %s need more memory than a read keeps",
	InventoryDigestMismatch:     "the manifest of %s does not have the expected digest",
	InventoryVersions:           "%s is of the versions of a bucket's objects, not of the current ones alone",
	InventoryOtherStorage:       "%s is not of this storage",
	InventoryReportTimeMissing:  "%s is a converted report that gives no time",
	InventoryScoped:             "%s is of part of the storage, not of the whole of it",
}

// invalidPartMessages are those of the reasons that name a part in the
// details. The part's path is the listing's own word, so no message has it.
var invalidPartMessages = map[InvalidInventoryReason]string{
	InventoryPartMissing:    "a part that the manifest of %s names is not there",
	InventoryNotRegularFile: "a part of %s is a link or not a regular file, or a folder on the way to it is a link",
	InventoryPartMismatch:   "a part of %s is not the one that its manifest names",
}

// checkedListing is how the refusals of a listing name it.
type checkedListing struct {
	storage extid.StorageID

	// location is the location in the details, nil for one without.
	location any

	// name is the listing in a message, and notAListing the whole message
	// of not_a_listing.
	name, notAListing string
}

func importedListing(id extid.StorageID, location string) checkedListing {
	return checkedListing{storage: id, location: location, name: "the listing at " + location, notAListing: "no listing that Varve can read is at " + location}
}

// refuse is INVALID_INVENTORY for reason, in its fixed message.
func (listing checkedListing) refuse(reason InvalidInventoryReason) error {
	return listing.refuseMore(reason, nil)
}

func (listing checkedListing) refuseMore(reason InvalidInventoryReason, more map[string]any) error {
	if reason == InventoryNotAListing {
		return listing.refuseWith(reason, listing.notAListing, more)
	}
	return listing.refuseWith(reason, fmt.Sprintf(invalidInventoryMessages[reason], listing.name), more)
}

// unread is the refusal of err, met reading the listing (ListingReader); any
// error that refuses no listing is returned as it is.
func (listing checkedListing) unread(err error) error {
	if refusal, refused := errors.AsType[*ListingRefusal](err); refused {
		if refusal.Part != "" {
			return listing.refuseWith(refusal.Reason, fmt.Sprintf(invalidPartMessages[refusal.Reason], listing.name), map[string]any{"part": refusal.Part})
		}
		return listing.refuse(refusal.Reason)
	}
	switch {
	case errors.Is(err, ErrNotAListing):
		return listing.refuse(InventoryNotAListing)
	case errors.Is(err, ErrIndexLimit):
		return listing.refuse(InventoryIndexLimit)
	}
	return err
}

func (listing checkedListing) refuseWith(reason InvalidInventoryReason, message string, more map[string]any) error {
	details := map[string]any{
		"storage_id": listing.storage.String(),
		"location":   listing.location,
		"reason":     string(reason),
	}
	maps.Copy(details, more)
	return apierr.New(codeInvalidInventory, message, details)
}

// putInUse puts the imported inventory recorded in use, as updateStorage
// with its inventory_id would, and answers it as the record then holds
// it. One in use already is answered as it is. A refusal is recorded as
// its use_error and is no failure of the import. It may be passed over
// (PutInventoryInUse).
func (importer *InventoryImporter) putInUse(ctx context.Context, id extid.StorageID, recorded InventoryRecord) (InventoryRecord, error) {
	if recorded.InUse || recorded.Location == nil {
		return recorded, nil
	}

	usable, err := importer.store.UsableInventory(ctx, recorded.ID)
	if err != nil {
		return InventoryRecord{}, err
	}
	if !usable.Record.InUse {
		err := importer.use(ctx, id, usable, *usable.Record.Location, func(use InventoryUse) error {
			_, err := importer.store.PutInventoryInUse(ctx, use, Instant(importer.now()))
			return err
		})
		if err != nil {
			return InventoryRecord{}, err
		}
	}

	stored, err := importer.store.UsableInventory(ctx, recorded.ID)
	return stored.Record, err
}

// resolveProvenance resolves and validates listing's Provenance, TimeBasis,
// and ReportFormat together. Legacy synthetic literals that leave both
// Provenance and TimeBasis empty default from ReportFormat and timestamps;
// any explicit unrecognized value or contradictory combination returns ok=false.
func (listing ImportedListing) resolveProvenance() (provenance ProvenanceKind, basis TimeBasis, ok bool) {
	if listing.Provenance == "" && listing.TimeBasis == "" {
		if listing.ReportFormat != "" {
			if !IsKnownStoreReportFormat(listing.ReportFormat) {
				return "", "", false
			}
			provenance = ProvenanceStoreReport
			if listing.ListingStartedAt != nil && listing.ListingFinishedAt != nil {
				basis = TimeBasisReport
			} else {
				basis = TimeBasisUnknown
			}
		} else {
			provenance = ProvenanceListing
			if listing.ListingStartedAt != nil && listing.ListingFinishedAt != nil {
				basis = TimeBasisListing
			} else {
				basis = TimeBasisUnknown
			}
		}
		return provenance, basis, true
	}

	switch listing.Provenance {
	case ProvenanceListing, ProvenanceExternal:
		if listing.ReportFormat != "" {
			return "", "", false
		}
	case ProvenanceStoreReport:
		if !IsKnownStoreReportFormat(listing.ReportFormat) {
			return "", "", false
		}
	default:
		return "", "", false
	}

	switch listing.TimeBasis {
	case TimeBasisListing, TimeBasisReport, TimeBasisStated, TimeBasisUnknown:
	default:
		return "", "", false
	}

	return listing.Provenance, listing.TimeBasis, true
}

func (listing ImportedListing) usesStoreReportLag() bool {
	provenance, basis, ok := listing.resolveProvenance()
	return ok && provenance == ProvenanceStoreReport && basis == TimeBasisReport
}

// keepsInUse reports whether the commit of listing leaves the inventory that
// the storage id has in use as it is (ImportKeepsInUse).
func (importer *InventoryImporter) keepsInUse(ctx context.Context, id extid.StorageID, listing ImportedListing) (bool, error) {
	selected, found, err := importer.store.InventoryInUse(ctx, id)
	if err != nil || !found {
		return false, err
	}
	return ImportKeepsInUse(
		ListingExtent{Scoped: listing.ScopePrefix != "", CurrentThrough: CurrentThroughPtr(listing.ListingFinishedAt, listing.usesStoreReportLag())},
		ListingExtent{Scoped: selected.Handle != nil && selected.Handle.ScopePrefix != "", CurrentThrough: CurrentThroughPtr(selected.ListingFinishedAt, selected.FromReport)},
	), nil
}

// use puts usable, whose files are at location, in use for the storage id by
// the transaction commit. A refusal is recorded as its use_error.
func (importer *InventoryImporter) use(ctx context.Context, id extid.StorageID, usable UsableInventory, location string, commit func(InventoryUse) error) error {
	err := CheckUsable(id, usable.Record)
	var use InventoryUse
	if err == nil {
		use, err = importer.preparer.PrepareInventoryUse(ctx, usable, location)
	}
	if refusal, refused := UseRefusal(err); refused {
		return importer.store.RecordInventoryUseRefusal(ctx, usable.Record.ID, refusal)
	}
	if err != nil {
		return err
	}
	return commit(use)
}

// checkListing reads the listing at the canonical location and refuses it
// by the first reason that holds.
func (importer *InventoryImporter) checkListing(ctx context.Context, id extid.StorageID, location string, binding RefreshBinding, expected string) (ImportedListing, error) {
	checked := importedListing(id, location)

	check := func(listing ImportedListing) error {
		return importer.refusal(checked, listing, listingTerms{manifestSHA256: expected, imported: true, allowExternal: binding.IsRemoteFilesystem(), maxBytes: maxListingBytes})
	}
	listing, err := importer.listings.ReadListing(ctx, location, binding, check)
	if err != nil {
		return ImportedListing{}, checked.unread(err)
	}
	listing.ListingStartedAt, listing.ListingFinishedAt = InstantPtr(listing.ListingStartedAt), InstantPtr(listing.ListingFinishedAt)

	return listing, check(listing)
}

// listingTerms are what a request makes of the checks of its listing.
type listingTerms struct {
	// manifestSHA256 is the hex digest the manifest must have, empty for any.
	manifestSHA256 string

	// imported takes a listing of one folder or key prefix, and a store's
	// own report: both come of an import, and not of a client's listing.
	imported bool

	// allowExternal admits ProvenanceExternal datasets (such as hdfs-fsimage
	// and external listings) when imported into a remote/imported Filesystem.
	allowExternal bool

	// maxBytes is the most bytes the listing's files hold together.
	maxBytes int64
}

// refusal is that of the first check, in the contract's order, that listing
// fails on terms, nil when it passes them all. The checks are of the manifest,
// and are made again once the rows are read. The cause
// UseRefusedNotOneFilesystem is given as a new listing can mend it.
func (importer *InventoryImporter) refusal(checked checkedListing, listing ImportedListing, terms listingTerms) error {
	untimed := listing.ListingStartedAt == nil || listing.ListingFinishedAt == nil
	provenance, basis, validProvenance := listing.resolveProvenance()
	switch {
	case terms.manifestSHA256 != "" && terms.manifestSHA256 != listing.ManifestSHA256:
		return checked.refuse(InventoryDigestMismatch)
	case !ValidSHA256(listing.ManifestSHA256), !validProvenance, untimed && provenance != ProvenanceStoreReport:
		return checked.refuse(InventoryNotAListing)
	case !untimed && listing.ListingStartedAt.After(listing.ListingFinishedAt.Add(futureAllowance)):
		return checked.refuseWith(InventoryNotAListing, checked.name+" says it began after it ended", nil)
	case provenance == ProvenanceExternal && (!terms.imported || !terms.allowExternal):
		return checked.refuseWith(InventoryNotAListing, checked.name+" is an external dataset, not a listing or store report", nil)
	case provenance == ProvenanceExternal && basis != TimeBasisStated && basis != TimeBasisReport:
		return checked.refuse(InventoryNotAListing)
	case provenance == ProvenanceListing && basis != TimeBasisListing:
		return checked.refuse(InventoryNotAListing)
	case provenance == ProvenanceStoreReport && !terms.imported:
		return checked.refuseWith(InventoryNotAListing, checked.name+" is a converted report, which only an import takes", nil)
	case listing.Versions:
		return checked.refuse(InventoryVersions)
	case listing.StatedBytes > terms.maxBytes:
		message := fmt.Sprintf("%s holds more than %d bytes", checked.name, terms.maxBytes)
		return checked.refuseWith(InventoryTooLarge, message, map[string]any{"limit_bytes": terms.maxBytes})
	case !listing.OfStorage:
		return checked.refuse(InventoryOtherStorage)
	case !listing.Whole && (listing.ScopePrefix == "" || !terms.imported):
		var more map[string]any
		if terms.imported && listing.NotOneFilesystem {
			more = map[string]any{"cause": UseRefusedNotOneFilesystem}
		}
		return checked.refuseMore(InventoryScoped, more)
	case untimed, provenance == ProvenanceStoreReport && basis != TimeBasisReport:
		return checked.refuse(InventoryReportTimeMissing)
	}

	if said := importer.inFuture(listing); said != "" {
		return checked.refuseWith(InventoryEndsInFuture, said, nil)
	}
	return nil
}

// inFuture is the message that refuses a listing with a time more than
// futureAllowance after the server's clock, "" for none. Such a time is not
// moved back to now, as it would keep every later reading out.
func (importer *InventoryImporter) inFuture(listing ImportedListing) string {
	latest := Instant(importer.now()).Add(futureAllowance)
	provenance, _, _ := listing.resolveProvenance()

	var said string
	switch {
	case provenance == ProvenanceStoreReport && listing.ListingFinishedAt.After(latest):
		said = "is dated " + listing.ListingFinishedAt.UTC().Format(contractTime)
	case listing.ListingFinishedAt.After(latest):
		said = "ended at " + listing.ListingFinishedAt.UTC().Format(contractTime)
	case listing.ListingStartedAt.After(latest):
		said = "began at " + listing.ListingStartedAt.UTC().Format(contractTime)
	case listing.PublishedAt != nil && listing.PublishedAt.After(latest):
		said = "was published at " + listing.PublishedAt.UTC().Format(contractTime)
	default:
		return ""
	}

	return "the listing says it " + said + ", later than now"
}

// newRow is the row of listing, read for the storage id, under a new
// inventory ID, with no location; use says it is put in use next.
func (importer *InventoryImporter) newRow(id extid.StorageID, listing ImportedListing, use bool) (ExternalInventory, error) {
	now := Instant(importer.now())
	inventoryID, err := extid.NewPayload(now, importer.random)
	if err != nil {
		return ExternalInventory{}, err
	}

	coverage := InventoryCoverageTruncated
	if listing.Full {
		coverage = InventoryCoverageFull
	}
	fileCount := listing.FileCount
	var useError *InventoryError
	if use {
		useError = useNotFinished()
	}

	var reportFormat string
	if provenance, _, ok := listing.resolveProvenance(); ok && provenance == ProvenanceStoreReport {
		reportFormat = listing.ReportFormat
	}

	return ExternalInventory{
		ID:           inventoryID,
		StorageID:    id,
		ImportedAt:   now,
		Snapshot:     listing.Snapshot,
		StorageMatch: listing.StorageMatch,
		ScopePrefix:  listing.ScopePrefix,
		UseError:     useError,
		Result: InventoryResult{
			Coverage:              coverage,
			UnreadEntriesOnly:     listing.UnreadEntriesOnly,
			FileCount:             &fileCount,
			SizeBytes:             listing.SizeBytes,
			AllocatedBytes:        listing.AllocatedBytes,
			LeftOut:               listing.LeftOut,
			ListingStartedAt:      listing.ListingStartedAt,
			ListingFinishedAt:     *listing.ListingFinishedAt,
			ReportFormat:          reportFormat,
			HierarchicalNamespace: listing.HierarchicalNamespace,
			ManifestSHA256:        listing.ManifestSHA256,
		},
	}, nil
}

// ValidSHA256 reports whether value is 64 lowercase hexadecimal digits.
func ValidSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ManifestSHA256 is the hex SHA-256 a contract digest holds; false when
// digest is not in that form.
func ManifestSHA256(digest string) (string, bool) {
	hex, found := strings.CutPrefix(digest, "sha256:")
	if !found || !ValidSHA256(hex) {
		return "", false
	}
	return hex, true
}
