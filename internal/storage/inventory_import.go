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
// ErrIndexLimit, ErrListingUnreachable and a ListingRefusal. It carries no
// cause, so nothing the listing or the store said reaches an answer.
var ErrNotAListing = errors.New("no listing can be read at the location")

// ErrIndexLimit reports a listing whose key indexes need more memory than
// a read of it keeps: no fault of the listing, but more of it than the
// reader holds at once. A ListingReader returns it in place of
// ErrNotAListing, and a reader of a recorded inventory marks a failure
// with it.
var ErrIndexLimit = errors.New("the listing's key indexes need more memory than a read keeps")

// ErrListingIncomplete reports a listing that says it did not reach the end of
// its scope, as one converted from a source known to lack entries does. It is
// recorded with truncated coverage and not put in use.
var ErrListingIncomplete = errors.New("the listing ended before it covered the storage")

// ErrListingUnreadEntries reports a listing of a Bucket that reached the end of
// its scope and could not read some entries on the way. A read of a Bucket's
// listing takes a key it lacks as absent, so the listing is not put in use. A
// Filesystem's is: a read of it says which folders lack entries.
var ErrListingUnreadEntries = errors.New("the listing could not read every entry of the storage")

// ErrListingUnreachable reports a listing whose object store did not answer, or
// answered that it cannot now. It says nothing of the listing, which a later
// read may find sound.
var ErrListingUnreachable = errors.New("the store of the listing does not answer now")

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

	// Incomplete is true when the listing says that it ended before it covered
	// its scope: it can never be put in use (ErrListingIncomplete).
	Incomplete bool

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

	// InventoryInUse reads the inventory currently in use for id, if any.
	InventoryInUse(ctx context.Context, id extid.StorageID) (InventoryInUse, bool, error)
}

// InventoryUsePreparer reads a listing to prepare putting an inventory in use,
// and reports whether this host may read a named listing location.
type InventoryUsePreparer interface {
	PrepareAutomaticUse(ctx context.Context, inventory UsableInventory, location string) (InventoryUse, error)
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
// message is the listing's name (checkedListing) and these words. message has
// the others.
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

// refuse is INVALID_INVENTORY for reason.
func (listing checkedListing) refuse(reason InvalidInventoryReason) error {
	return listing.refuseWith(reason, nil)
}

// notAListingCauses are the messages of not_a_listing for a manifest that can be
// read, by the cause in the details: the listing's name and these words.
var notAListingCauses = map[string]string{
	causeBeganAfterEnd:   " says it began after it ended",
	causeExternal:        " is an external dataset, not a listing or store report",
	causeConvertedReport: " is a converted report, which only an import takes",
}

// The causes of not_a_listing.
const (
	causeBeganAfterEnd   = "began_after_end"
	causeExternal        = "external_dataset"
	causeConvertedReport = "converted_report"
)

// futureCauses are what the messages of ends_in_future say of the time at fault,
// by the cause in the details.
var futureCauses = map[string]string{
	causeEnd:         "ended at",
	causeStart:       "began at",
	causePublication: "was published at",
	causeReportTime:  "is dated",
}

// The causes of ends_in_future: which time is at fault.
const (
	causeEnd         = "end"
	causeStart       = "start"
	causePublication = "publication"
	causeReportTime  = "report_time"
)

// message is the message of a refusal with details, made from them alone, so
// that a refusal recorded without it reads as it did (CommitRefusal). It is ""
// for details that no refusal has.
func (listing checkedListing) message(details map[string]any) string {
	named, _ := details["reason"].(string)
	reason := InvalidInventoryReason(named)
	cause, _ := details["cause"].(string)
	if _, given := details["part"].(string); given {
		if form := invalidPartMessages[reason]; form != "" {
			return fmt.Sprintf(form, listing.name)
		}
		return ""
	}
	switch reason {
	case InventoryNotAListing:
		if words := notAListingCauses[cause]; words != "" {
			return listing.name + words
		}
		return listing.notAListing
	case InventoryTooLarge:
		return fmt.Sprintf("%s holds more than %v bytes", listing.name, wholeNumber(details["limit_bytes"]))
	case InventoryEndsInFuture:
		if words := futureCauses[cause]; words != "" {
			return fmt.Sprintf("the listing says it %s %v, later than now", words, details["time"])
		}
		return ""
	}
	if form := invalidInventoryMessages[reason]; form != "" {
		return fmt.Sprintf(form, listing.name)
	}
	return ""
}

// wholeNumber is value, a count in the details of a refusal, which JSON reads
// back as a float64, as an integer.
func wholeNumber(value any) any {
	if number, ok := value.(float64); ok {
		return int64(number)
	}
	return value
}

// CommitRefusal is the INVALID_INVENTORY that failed the commit of record, from
// what the record holds of it, with its message; false when it holds no such
// refusal.
func CommitRefusal(record InventoryRecord) (*apierr.Error, bool) {
	failure := record.ListingError
	if failure == nil || failure.Code != string(codeInvalidInventory) {
		return nil, false
	}
	listing := droppedListing(record.StorageID)
	if record.Location != nil {
		listing = importedListing(record.StorageID, *record.Location)
	}
	message := listing.message(failure.Details)
	if message == "" || failure.Details["storage_id"] != listing.storage.String() || failure.Details["location"] != listing.location {
		return nil, false
	}
	details := maps.Clone(failure.Details)
	if limit, given := details["limit_bytes"]; given {
		details["limit_bytes"] = wholeNumber(limit)
	}
	return apierr.New(codeInvalidInventory, message, details), true
}

// unread is the refusal of err, met reading the listing (ListingReader), and
// UNAVAILABLE for a store that does not answer; any other error is returned as
// it is.
func (listing checkedListing) unread(err error) error {
	if refusal, refused := errors.AsType[*ListingRefusal](err); refused {
		if refusal.Part != "" {
			return listing.refuseWith(refusal.Reason, map[string]any{"part": refusal.Part})
		}
		return listing.refuse(refusal.Reason)
	}
	switch {
	case errors.Is(err, ErrNotAListing):
		return listing.refuse(InventoryNotAListing)
	case errors.Is(err, ErrIndexLimit):
		return listing.refuse(InventoryIndexLimit)
	case errors.Is(err, ErrListingUnreachable):
		return apierr.Wrap(apierr.CodeUnavailable, "the store of "+listing.name+" does not answer now; try again later", nil, err)
	}
	return err
}

// refuseWith is refuse with more details.
func (listing checkedListing) refuseWith(reason InvalidInventoryReason, more map[string]any) error {
	details := map[string]any{
		"storage_id": listing.storage.String(),
		"location":   listing.location,
		"reason":     string(reason),
	}
	maps.Copy(details, more)
	return apierr.New(codeInvalidInventory, listing.message(details), details)
}

// resolveProvenance validates listing's Provenance, TimeBasis, and
// ReportFormat through NormalizeProvenance.
func (listing ImportedListing) resolveProvenance() (Provenance, bool) {
	return NormalizeProvenance(Provenance{
		Kind:         listing.Provenance,
		TimeBasis:    listing.TimeBasis,
		ReportFormat: listing.ReportFormat,
	}, listing.ListingStartedAt != nil && listing.ListingFinishedAt != nil)
}

func (listing ImportedListing) usesStoreReportLag() bool {
	provenance, ok := listing.resolveProvenance()
	return ok && provenance.UsesStoreReportLag()
}

// keepsInUse reports whether the commit of listing leaves the inventory that
// the storage id has in use as it is (ImportKeepsInUse). An incomplete listing is
// refused instead, whatever is in use.
func (importer *InventoryImporter) keepsInUse(ctx context.Context, id extid.StorageID, listing ImportedListing) (bool, error) {
	if listing.Incomplete {
		return false, nil
	}
	selected, found, err := importer.store.InventoryInUse(ctx, id)
	if err != nil || !found {
		return false, err
	}
	return ImportKeepsInUse(
		ListingExtent{Scoped: listing.ScopePrefix != "", CurrentThrough: CurrentThroughPtr(listing.ListingFinishedAt, listing.usesStoreReportLag())},
		ListingExtent{Scoped: selected.Handle != nil && selected.Handle.ScopePrefix != "", CurrentThrough: CurrentThroughPtr(selected.ListingFinishedAt, selected.FromReport)},
	), nil
}

// prepareUse reads usable, a completed inventory whose files are at location, to
// put it in use. UseRefusal tells its refusals from other errors.
func (importer *InventoryImporter) prepareUse(ctx context.Context, usable UsableInventory, location string) (InventoryUse, error) {
	if err := CheckUsable(usable.Record.StorageID, usable.Record); err != nil {
		return InventoryUse{}, err
	}
	return importer.preparer.PrepareAutomaticUse(ctx, usable, location)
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
	provenance, validProvenance := listing.resolveProvenance()
	switch {
	case terms.manifestSHA256 != "" && terms.manifestSHA256 != listing.ManifestSHA256:
		return checked.refuse(InventoryDigestMismatch)
	case !ValidSHA256(listing.ManifestSHA256), !validProvenance, untimed && provenance.Kind != ProvenanceStoreReport:
		return checked.refuse(InventoryNotAListing)
	case !untimed && listing.ListingStartedAt.After(listing.ListingFinishedAt.Add(futureAllowance)):
		return checked.refuseWith(InventoryNotAListing, map[string]any{"cause": causeBeganAfterEnd})
	case provenance.Kind == ProvenanceExternal && (!terms.imported || !terms.allowExternal):
		return checked.refuseWith(InventoryNotAListing, map[string]any{"cause": causeExternal})
	case provenance.Kind == ProvenanceExternal && provenance.TimeBasis != TimeBasisStated && provenance.TimeBasis != TimeBasisReport:
		return checked.refuse(InventoryNotAListing)
	case provenance.Kind == ProvenanceListing && provenance.TimeBasis != TimeBasisListing:
		return checked.refuse(InventoryNotAListing)
	case provenance.Kind == ProvenanceStoreReport && !terms.imported:
		return checked.refuseWith(InventoryNotAListing, map[string]any{"cause": causeConvertedReport})
	case listing.Versions:
		return checked.refuse(InventoryVersions)
	case listing.StatedBytes > terms.maxBytes:
		return checked.refuseWith(InventoryTooLarge, map[string]any{"limit_bytes": terms.maxBytes})
	case !listing.OfStorage:
		return checked.refuse(InventoryOtherStorage)
	case !listing.Whole && (listing.ScopePrefix == "" || !terms.imported):
		var more map[string]any
		if terms.imported && listing.NotOneFilesystem {
			more = map[string]any{"cause": UseRefusedNotOneFilesystem}
		}
		return checked.refuseWith(InventoryScoped, more)
	case untimed, provenance.Kind == ProvenanceStoreReport && provenance.TimeBasis != TimeBasisReport:
		return checked.refuse(InventoryReportTimeMissing)
	}

	if cause, at := importer.inFuture(listing, provenance.Kind == ProvenanceStoreReport); at != nil {
		return checked.refuseWith(InventoryEndsInFuture, map[string]any{"cause": cause, "time": at.UTC().Format(contractTime)})
	}
	return nil
}

// inFuture is the first of the times of listing, its end, start and publication,
// that is more than futureAllowance after the server's clock, with which one it is
// (futureCauses), nil for none. The time of a report stands for its end. Such a
// time is not moved back to now, as it would keep every later reading out.
func (importer *InventoryImporter) inFuture(listing ImportedListing, report bool) (string, *time.Time) {
	latest := Instant(importer.now()).Add(futureAllowance)
	end := causeEnd
	if report {
		end = causeReportTime
	}
	for _, stated := range []struct {
		cause string
		at    *time.Time
	}{{end, listing.ListingFinishedAt}, {causeStart, listing.ListingStartedAt}, {causePublication, listing.PublishedAt}} {
		if stated.at != nil && stated.at.After(latest) {
			return stated.cause, stated.at
		}
	}
	return "", nil
}

// newRow is what the inventory of listing, read for the storage id, holds.
func (importer *InventoryImporter) newRow(id extid.StorageID, listing ImportedListing) ExternalInventory {
	coverage := InventoryCoverageTruncated
	if listing.Full {
		coverage = InventoryCoverageFull
	}
	fileCount := listing.FileCount

	var reportFormat string
	if provenance, ok := listing.resolveProvenance(); ok && provenance.Kind == ProvenanceStoreReport {
		reportFormat = provenance.ReportFormat
	}

	return ExternalInventory{
		StorageID:    id,
		Snapshot:     listing.Snapshot,
		StorageMatch: listing.StorageMatch,
		ScopePrefix:  listing.ScopePrefix,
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
	}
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
