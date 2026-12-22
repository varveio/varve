// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/pathcond"
)

// Repository-level outcomes retain storage semantics without exposing SQL.
var (
	// ErrFilesystemNotFound reports a missing concrete Filesystem lookup.
	ErrFilesystemNotFound = errors.New("filesystem not found")
	// ErrBucketNotFound reports a missing concrete Bucket lookup.
	ErrBucketNotFound = errors.New("bucket not found")
	// ErrStorageNotFound reports a missing storage resource before a scoped lookup.
	ErrStorageNotFound = errors.New("storage resource not found")
	// ErrPathRecordNotFound reports a missing sparse path inside the adapter.
	ErrPathRecordNotFound = errors.New("prefix not found")
	// ErrPathNotRegistered reports that refresh addressed a path with no path row.
	ErrPathNotRegistered = errors.New("path is not registered")
	// ErrInventoryHandleChanged reports that the attached inventory is no
	// longer what a refresh selected.
	ErrInventoryHandleChanged = errors.New("attached inventory changed")
	// ErrSlugConflict reports a slug already owned by another Filesystem or
	// Bucket; slugs are unique across all storage resources.
	ErrSlugConflict = errors.New("storage slug conflict")
	// ErrCloudAccountNotFound reports a missing cloud account.
	ErrCloudAccountNotFound = errors.New("cloud account not found")
	// ErrCloudAccountConflict reports a cloud account whose slug, or whose
	// provider and provider account ID, another cloud account already has.
	ErrCloudAccountConflict = errors.New("cloud account conflict")
	// ErrCloudAccountInUse reports removing a cloud account a Bucket refers to.
	ErrCloudAccountInUse = errors.New("cloud account in use")
	// ErrCloudAccountMismatch reports a cloud account a Bucket cannot belong
	// to; ValidateBucketCloudAccount returns it.
	ErrCloudAccountMismatch = errors.New("cloud account mismatch")
)

// ErrMachineNotFound reports a missing machine lookup.
var ErrMachineNotFound = errors.New("machine not found")

// MachineNameRequiredError reports that the record's own machine had to be
// created and the host name gave no valid, free, unreserved name for it.
type MachineNameRequiredError struct {
	// Name is what the host name gave, or nil when it gave nothing usable.
	Name *string
}

// Error returns a stable message.
func (err *MachineNameRequiredError) Error() string {
	return "this machine needs a name"
}

// OtherMachineError reports a Filesystem whose locator is valid on another
// machine, so this record cannot read, refresh, or bind its storage.
type OtherMachineError struct {
	FilesystemID extid.Payload
	Machine      string
}

// Error returns a stable message without the machine name.
func (err *OtherMachineError) Error() string {
	return "filesystem is on another machine"
}

// SlugConflictError reports the resource that already owns a requested slug:
// a machine, a Filesystem or a Bucket.
type SlugConflictError struct {
	Slug  string
	Owner extid.ID
}

// Error returns the sentinel-compatible message.
func (err *SlugConflictError) Error() string {
	return ErrSlugConflict.Error()
}

// Unwrap allows errors.Is(err, ErrSlugConflict) to match.
func (err *SlugConflictError) Unwrap() error {
	return ErrSlugConflict
}

// MachineRef names a Filesystem's parent machine.
type MachineRef struct {
	ID   extid.Payload
	Name string
}

// OwnMachine is the record's own machine as a write that needs it creates it
// when the record has none: its new ID, and the name the host name gave, or
// "" when that is not a valid, unreserved name.
type OwnMachine struct {
	ID   extid.Payload
	Name string
}

// FilesystemRecord is the adapter-neutral persisted Filesystem state.
type FilesystemRecord struct {
	// VolumeID is the observed volume identity, or nil when unavailable.
	VolumeID *VolumeID

	InventoryID *extid.Payload
	ID          extid.Payload
	// Slug is the Filesystem's alias, or nil when it has none.
	Slug            *string
	DeclaredLocator string
	CurrentLocator  string
	// Machine is the parent machine, where CurrentLocator is valid.
	Machine MachineRef
	// OnRecordMachine reports whether the parent is the record's own machine.
	// Only those Filesystems are found by containment, refresh, or have
	// their marker written.
	OnRecordMachine bool
	// LiveListing records whether varve may list the tree live.
	LiveListing bool
	// InventoryRetention is which of its managed inventories it keeps.
	InventoryRetention InventoryRetention
	// MarkerExpected records whether the Filesystem expects its marker at
	// its locator.
	MarkerExpected bool
	// BootVolumeGroup is where a Mac shows its boot Data volume's
	// Filesystem, nil for every other Filesystem.
	BootVolumeGroup *BootVolumeGroup
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// BucketRecord is the adapter-neutral persisted Bucket and provider binding.
type BucketRecord struct {
	// publicEndpoint restricts a transient read to the provider service.
	publicEndpoint bool
	InventoryID    *extid.Payload
	ID             extid.Payload
	Slug           string
	Provider       BucketProvider
	// Namespace is the scope a Bucket's name is unique in, set when it is
	// added and never changed: with Provider and Name it is which real bucket
	// this is.
	Namespace    string
	Name         string
	Region       *string
	EndpointURL  *string
	UsePathStyle *bool
	// LocationType and DualRegions are a GCS Bucket's location beside its
	// Region; nil for S3 and for a GCS Bucket with no location.
	LocationType *string
	DualRegions  []string
	// AccountKind and Redundancy are, with Region, the settings an Azure
	// container's storage account is priced by: all three or none, and nil
	// for S3 and GCS. Every container of a storage account shares them.
	AccountKind *string
	Redundancy  *string
	// AWSProfile names the AWS shared-configuration profile that reads an S3
	// Bucket, in place of its cloud account's; nil for none.
	AWSProfile *string
	// CloudAccount is the cloud account that owns the Bucket; nil for none.
	CloudAccount *extid.Payload
	// CloudAccountAWSProfile is that cloud account's profile, which reads the
	// Bucket when it has none of its own. A repository fills it on a read and
	// ignores it on a write.
	CloudAccountAWSProfile *string
	// Anonymous records that the Bucket is public: every read of it sends
	// no credentials. It is never true beside an AWSProfile or a
	// CloudAccount.
	Anonymous bool
	// LiveListing records whether varve may list the Bucket from its provider.
	LiveListing bool
	// InventoryRetention is which of its managed inventories it keeps.
	InventoryRetention InventoryRetention
	// UnreadSettings reports that the stored settings hold one this binary
	// does not know, which a newer binary wrote: the Bucket is shown with
	// the settings it knows, and is neither listed nor changed.
	UnreadSettings bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// ReadProfile is the AWS profile that reads the Bucket: its own, else its
// cloud account's, else nil for the ambient credential chain.
func (record BucketRecord) ReadProfile() *string {
	if record.AWSProfile != nil {
		return record.AWSProfile
	}

	return record.CloudAccountAWSProfile
}

// PublicEndpoint reports whether this transient binding uses only the provider service.
func (record BucketRecord) PublicEndpoint() bool { return record.publicEndpoint }

// PathRecord is the adapter-neutral sparse path authority.
type PathRecord struct {
	// StorageID is the owner: a Filesystem, a Bucket, or a machine at its root.
	StorageID    extid.StorageOrMachineID
	Path         string
	RegisteredAt time.Time
	UpdatedAt    time.Time
	Description  *string
	Attributes   map[string]AttributeValue
	Observation  *ObservationRecord
	// RegistrationMethod is how the path came to be registered.
	RegistrationMethod RegistrationMethod
}

// RegistrationMethod is pathcond.RegistrationMethod.
type RegistrationMethod = pathcond.RegistrationMethod

// The registration methods the record holds, as pathcond defines them.
const (
	RegisteredManually      = pathcond.RegisteredManually
	RegisteredByObjectCount = pathcond.RegisteredByObjectCount
	RegisteredAsParent      = pathcond.RegisteredAsParent
)

// AttributeValue is one supported direct JSON scalar.
type AttributeValue = any

// MetadataState is one snapshot of optional registration state and the direct
// ancestor tags needed to resolve effective metadata at its address.
type MetadataState struct {
	Registration *PathRecord
	// RegistrationKey is Registration's key; zero when Registration is nil
	// or is a machine's root, which has no registration of its own.
	RegistrationKey RegistrationKey
	Tags            []TagRecord
}

// RegistrationKey identifies one registration of a path: the row that a
// write registering an unregistered path creates, until the path is
// unregistered. A store gives each registration a nonzero key that no
// other registration of the record has had or will have, through
// migrations and sequence maintenance too, so a path unregistered and
// registered again has a new key even when the two registrations have the
// same registered_at. A PostgreSQL store can use a BIGINT identity that it
// never resets or reuses. Zero is no registration. The key means nothing
// outside the store that gave it and never leaves the server in readable
// form: a cursor whose page ends at a long path carries it encrypted.
//
// The key identifies the row, not a person's act of registering it.
// Converting an automatic registration to a manual one resets its times
// and observation and advances its generation but keeps its key, as does
// any other write to a registered path. So a claim by an automatic
// registration's key finds the manual registration made from it, and so
// does the read after an independent batch. A caller that needs the
// registration it holds to be the same act of registering must also check
// the RegistrationMethod, or the registered_at, of what it finds. No
// caller does today: the writes that convert read their key after the
// conversion, and nothing else claims an automatic registration.
type RegistrationKey int64

// RegistrationWriteResult reports one batch write. Created means the write
// registered a previously absent path. State is the path's state, with its
// RegistrationKey, as the write's own transaction read it, or after an
// independent batch the read after the whole batch of that same
// registration (PathRepository.ApplyRegistrations): a later call cannot
// change it. Err is set only for a failed independent write; an atomic
// batch reports failure as RegistrationWriteError.
type RegistrationWriteResult struct {
	Created         bool
	MetadataChanged bool
	State           MetadataState
	Err             error
}

// RegistrationWriteError attributes an atomic batch failure to one write. The
// whole batch was rolled back.
type RegistrationWriteError struct {
	Index int
	Err   error
}

// Error returns the attributed write failure.
func (err *RegistrationWriteError) Error() string {
	return fmt.Sprintf("registration write %d: %v", err.Index, err.Err)
}

// Unwrap returns the attributed write failure.
func (err *RegistrationWriteError) Unwrap() error {
	return err.Err
}

// ObservationRecord is the complete nullable current-observation group owned
// by a path row.
type ObservationRecord struct {
	// UnreadEntriesOnly counts unread entries when they alone truncated coverage.
	UnreadEntriesOnly *int64

	Kind                  observation.Kind
	Coverage              observation.Coverage
	Exact                 *ExactRecord
	Stats                 *StatsRecord
	ObservedAt            time.Time
	PermissionDeniedCount int64
	NestedMountCount      int64
	SymlinkCount          int64
	BudgetCount           int64
	IOErrorCount          int64

	// Source identifies the evidence used to publish this observation.
	Source ObservationSource

	// Run is the manifest SHA-256 of the Swath run an inventory observation
	// was computed from; empty unless Source is ObservationSourceInventory.
	Run string

	// InventoryID identifies the recorded inventory that supplied the observation.
	InventoryID *extid.Payload

	// WrittenInto is the version of an inventory a refresh of a folder or
	// path wrote this live figure into; nil when none did, and always
	// for a figure read from an inventory, whose InventoryID and Run name
	// its version.
	WrittenInto *InventoryVersion
}

// FromVersion is the version of an inventory the figure belongs to: the
// one a refresh of a folder wrote it into, else the one a read from an
// inventory read it from. It is false for a live figure written into none.
func (record ObservationRecord) FromVersion() (InventoryVersion, bool) {
	switch {
	case record.WrittenInto != nil:
		return *record.WrittenInto, true
	case record.Source == ObservationSourceInventory && record.InventoryID != nil:
		return InventoryVersion{InventoryID: *record.InventoryID, ManifestSHA256: record.Run}, true
	}
	return InventoryVersion{}, false
}

// OfInventory reports whether the observation is a figure of inventory:
// one read from it, or one a refresh of a folder wrote into a version of
// it (FromVersion). Such a figure is in the inventory, however much later
// than the inventory's listing it was observed.
func (record ObservationRecord) OfInventory(inventory *extid.Payload) bool {
	version, ok := record.FromVersion()
	return ok && inventory != nil && version.InventoryID == *inventory
}

// ObservationSource identifies where an observation's evidence came from.
type ObservationSource string

const (
	// ObservationSourceLive is a live provider or filesystem read.
	ObservationSourceLive ObservationSource = "live"
	// ObservationSourceInventory is a Swath inventory run.
	ObservationSourceInventory ObservationSource = "inventory"
)

// ExactRecord is the retained fact group for the exact file or object at an address.
type ExactRecord struct {
	// Bytes is the measure used by the current API.
	Bytes          int64
	SizeBytes      *int64
	AllocatedBytes *int64
	ModifiedAt     *time.Time
}

// StatsRecord is the retained inclusive aggregate for a navigable path.
// SizeBytes and AllocatedBytes are sums of the known values, and LeftOut
// counts what they leave out.
type StatsRecord struct {
	Count int64
	// Bytes is the measure used by the current API.
	Bytes          int64
	SizeBytes      *int64
	AllocatedBytes *int64
	ModifiedAt     *time.Time
	LeftOut
}

// LeftOut counts what a sum of the known values leaves out (Measure, "A
// sum of what is known"): the files whose length, and the entries whose
// space on disk, the listing does not record. Both are 0 when the sums are
// whole. A sum of no known value is nil beside a count above 0.
type LeftOut struct {
	UnsizedFiles      int64
	UnmeasuredEntries int64
}

// Add adds other's counts to l.
func (l *LeftOut) Add(other LeftOut) {
	l.UnsizedFiles += other.UnsizedFiles
	l.UnmeasuredEntries += other.UnmeasuredEntries
}

// TagRecord is one direct tag attached to a sparse path.
type TagRecord struct {
	Path  string
	Key   string
	Value string
}

// RefreshRepository is what a refresh reads and writes of the record: the
// storage's inventory handle and records, the bindings its reads use, and
// the conditional publication of what a refresh observed, whether read
// live, from the inventory in use, from a listing named, or written into a
// new version of the inventory in use. It reads Filesystems and Buckets
// as the service whose paths are refreshed reads them (RefreshSupport), so
// that a composition that changes them, a read-only server's with live
// listing off, changes them for both.
type RefreshRepository interface {
	InventoryRepository

	// GetFilesystemByID reads a Filesystem by ID, or ErrFilesystemNotFound.
	GetFilesystemByID(ctx context.Context, id extid.Payload) (FilesystemRecord, error)

	// GetBucketByID reads a Bucket by ID, or ErrBucketNotFound.
	GetBucketByID(ctx context.Context, id extid.Payload) (BucketRecord, error)

	// GetRegisteredPath reads a registered path row, or ErrPathRecordNotFound.
	GetRegisteredPath(ctx context.Context, owner extid.StorageOrMachineID, path string) (PathRecord, error)

	// ClaimRegistrationObservation reads, in one transaction, a
	// registered path's registration, refresh generation and the inventory
	// handle attached then, with its key (FirstObservationClaim). It
	// fences nothing. A nonzero key is the registration the claim must
	// find, and is checked first: another one at the path, or none, is
	// ErrRegistrationGone, even when that other one has an observation.
	// Then a path that has an observation is ErrAlreadyObserved unless
	// replace is true, and, for a zero key, an absent one is
	// ErrPathRecordNotFound. A row whose stored registered_at is
	// malformed fails the claim. An implementation compares keys, never
	// registration times, which two registrations can share.
	ClaimRegistrationObservation(ctx context.Context, id extid.StorageID, path string, key RegistrationKey, replace bool) (FirstObservationClaim, error)

	// PublishRegistrationObservation writes record to path, in one
	// transaction, only while the path is still the claimed registration,
	// by its key, at the claimed generation. With replace it advances the
	// generation. Otherwise it requires an unobserved row. It reports
	// whether it wrote; a registration gone since the claim is
	// ErrRegistrationGone. It writes only while the attached inventory is
	// still the claimed one, or still none, and returns
	// ErrInventoryHandleChanged otherwise. Each of these checks MUST still
	// hold when the write commits: under PostgreSQL's READ COMMITTED, a
	// conditional UPDATE whose WHERE clause carries them, or row locks
	// (SELECT ... FOR UPDATE) on the path's row and the storage's
	// attachment taken before they are read, not a read followed by an
	// unconditional write. A record of a kind the storage cannot hold
	// (observation.KindValidFor) is refused, and writes nothing.
	PublishRegistrationObservation(ctx context.Context, id extid.StorageID, path string, claim FirstObservationClaim, record ObservationRecord, replace bool) (bool, error)

	// InventoryListingBinding returns the binding a live read of the
	// resource uses; a Filesystem on another machine fails with
	// *OtherMachineError. It fences nothing.
	InventoryListingBinding(context.Context, extid.StorageID) (RefreshBinding, error)

	// InventoryAttachmentBinding returns the binding a read of the
	// resource's inventory uses. It fences nothing.
	InventoryAttachmentBinding(context.Context, extid.StorageID) (RefreshBinding, error)

	// InventoryInUse reads the inventory the storage has in use, with the
	// handle of its listing, in one snapshot; false when it has none.
	InventoryInUse(context.Context, extid.StorageID) (InventoryInUse, bool, error)

	// RegisteredPathsUnder lists path and every registered path it is
	// above, in byte order, as their rows are now.
	RegisteredPathsUnder(ctx context.Context, id extid.StorageID, path string) ([]RegisteredPathState, error)

	// PublishPathRefresh settles read (PathRead.Settle) against path and
	// the registered paths under it inside one write transaction and
	// writes what it gives, or nothing when it refuses. A path named that
	// is no longer registered is ErrPathRecordNotFound. An observation of
	// a kind the storage cannot hold (observation.KindValidFor) refuses
	// the read, as it refuses PublishRegistrationObservation.
	PublishPathRefresh(ctx context.Context, id extid.StorageID, read PathRead) (PathRefreshResult, error)

	// PublishNamedRefresh writes a refresh read from a listing named
	// behind its fence, in one write transaction: it checks the inventory
	// again there as before the read (CheckNamedFence), so that nothing is
	// written once it is gone, changed or no longer the listing read, then
	// settles read against the path and the registered paths under it as
	// their rows are there, and writes every observation the settlement
	// gives. An inventory gone is ErrInventoryNotFound.
	PublishNamedRefresh(ctx context.Context, id extid.StorageID, fence NamedListingFence, read PathRead) (PathRefreshResult, error)

	// PublishInventoryVersion publishes a new version of the storage's
	// inventory in use in one write transaction, or refuses with
	// ErrInventoryVersionChanged, writing nothing, when the inventory in
	// use is no longer update.Expected. It settles the read of the path
	// refreshed, the registered paths under it and those above it as from
	// the inventory at the new manifest, carries or clears the stored
	// totals as update decides, and sets the new manifest, coverage and
	// totals on the inventory and its handle. The result is the read's
	// settlement, a live read's.
	PublishInventoryVersion(ctx context.Context, id extid.StorageID, update InventoryVersionUpdate) (PathRefreshResult, error)
}

// FilesystemChildrenSource lists a Filesystem's contents from an open root
// owned by the caller, without persistence.
type FilesystemChildrenSource interface {
	ListFilesystemChildren(context.Context, *os.File, FilesystemContentsRequest) (FilesystemContentsResult, error)
}

// BucketChild is one immediate Bucket child, from a live listing or an
// attached inventory, before sparse path state joins.
type BucketChild struct {
	Path            string
	Type            EntryKind
	Navigable       bool
	ExactBytes      *int64
	ExactModifiedAt *time.Time

	// ListingStats is a grouped prefix's recursive totals when the producer
	// read them as listing evidence; nil otherwise.
	ListingStats *ListingStats

	// NotSized marks a prefix whose totals a page with BoundedSums left
	// out, as summing them would read too much.
	NotSized bool

	// Classes are the row's objects by storage class and size band, as
	// the request's ClassSplit asks: a prefix's objects, the ones
	// ListingStats counts, or an object row's own object. Nil when the
	// request asks for none, the page is listed live, the objects were not
	// counted or not all read, or one has no size or a sum overflows.
	Classes []ClassBand
}

// ClassSplit asks an inventory-served page for each row's objects by
// storage class and size band (BucketChild.Classes). SizeBounds are positive
// and ascending: band i holds the sizes below SizeBounds[i] and not below
// SizeBounds[i-1], and the last band the sizes not below the last bound.
type ClassSplit struct {
	SizeBounds []int64

	// Pricing names the price line the rows are priced at. An inventory
	// cursor keeps it, and a continuation under another price line, or
	// none, is refused as a cursor that no longer matches.
	Pricing string
}

// ClassBand is a row's objects of one storage class whose sizes lie in one
// band of its ClassSplit.
type ClassBand struct {
	// Class is the objects' storage class, "" for objects with none.
	Class string

	// Below is the band's exclusive upper size bound, 0 for the last band,
	// which has none.
	Below int64

	Objects int64
	Bytes   int64
}

// BucketChildrenRequest constrains one shallow Bucket listing.
type BucketChildrenRequest struct {
	ID          extid.StorageID
	Scope       string
	Limit       int
	Cursor      *string
	MaxDuration time.Duration

	// Live asks for the provider's listing even when an inventory is
	// attached or the Bucket's live listing is off.
	Live bool

	// Anonymous reads a live page without credentials, whatever the
	// server's environment holds.
	Anonymous bool

	// Classes asks an inventory-served page to split each row's objects
	// by storage class and size band; nil asks for no split.
	Classes *ClassSplit

	// Handle, when set, is the inventory handle an inventory-served page
	// reads, in place of the one the reader would look up, so that the
	// caller's handle and the page's rows are of one inventory.
	Handle *InventoryHandleRecord

	// RawKeys keeps an inventory row whose key is not UTF-8 or holds a NUL,
	// for a caller that carries keys as bytes; without it such a row is
	// skipped.
	RawKeys bool

	// BoundedSums sums an inventory page's child prefixes only where that
	// is cheap, so that the page answers quickly however large the level
	// is: a prefix that holds too many objects, or that the page's time
	// for counts and sums does not reach, is NotSized, with no totals. It
	// reads nothing under a prefix that Stored, when set, reports the
	// caller has the totals of from the record, by the count of files
	// those totals give.
	BoundedSums bool
	Stored      func(ctx context.Context, paths []string) (map[string]int64, error)
}

// BucketChildrenResult is one completed or time-limited shallow Bucket listing.
type BucketChildrenResult struct {
	Items      []BucketChild
	Total      *int64
	NextCursor *string
	Truncated  bool
	ObservedAt time.Time

	// UnreadEntries counts the entries an inventory's listing may lack,
	// where it knows how many, and Incomplete says it may lack entries it
	// does not count, as a listing that stopped early does: its counts
	// are then lower bounds.
	UnreadEntries int64
	Incomplete    bool

	// Source names the producer that served the page.
	Source EntrySource
}

// BucketChildrenSource lists immediate Bucket rows without changing sparse
// path state.
type BucketChildrenSource interface {
	ListBucketChildren(context.Context, BucketRecord, BucketChildrenRequest) (BucketChildrenResult, error)
}

// InventoryReader is what a service reads levels, keys and totals of
// inventories, and a Bucket's levels live, through (Readers.Buckets): the
// levels of a listing of entries and the checks made before one is read
// or served again, a key of a Bucket a path resolves to, the own totals of
// the Filesystems a grouped query reads, the counts of stored totals, and
// where a public GCS Bucket is kept.
type InventoryReader interface {
	BucketChildrenSource
	FilesystemInventoryChildrenSource
	FiguresCounter

	// TotalFilesystemInventoryDirectories measures together the
	// directories of one page of a Filesystem's inventory level, whose
	// totals the level was listed without.
	TotalFilesystemInventoryDirectories(ctx context.Context, id extid.StorageID, filesystem FilesystemRecord, handle InventoryHandleRecord, path string, directories []FilesystemInventoryDirectory) ([]FilesystemEntry, error)

	// CheckLevelSortable refuses, with SORT_READ_LIMIT, a Bucket level
	// under prefix, read from its inventory, that has too many entries to
	// order, or holds too many objects for every one of its child
	// prefixes to be summed for a sort. It is asked before the level is
	// read whole.
	CheckLevelSortable(ctx context.Context, bucket BucketRecord, id extid.StorageID, handle InventoryHandleRecord, prefix string) error

	// CheckInventoryListing checks again, before a level cached from the
	// listing handle names is served, that the listing is still the one
	// handle names and one the reader reads.
	CheckInventoryListing(ctx context.Context, id extid.StorageID, handle InventoryHandleRecord) error

	// BucketObjectPresent looks up one exact key of a Bucket, in its
	// inventory when handle is not nil and else live, anonymously with
	// anonymous. A confirmed miss of an inventory is ErrNotInInventory.
	BucketObjectPresent(ctx context.Context, id extid.StorageID, bucket BucketRecord, key string, handle *InventoryHandleRecord, anonymous bool) (bool, error)

	// InventoryBucketFolder looks up one key of a Bucket in the version of
	// its inventory handle names (KeyInInventory), with one lookup, and
	// with folder a page of one entry under key+"/". A version no longer
	// readable is ErrInventoryMoved.
	InventoryBucketFolder(ctx context.Context, id extid.StorageID, bucket BucketRecord, key string, handle InventoryHandleRecord, folder bool) (KeyInInventory, error)

	// ReadGroupOwn reads the inventory in use of the Filesystem id into
	// the own totals of the members of selection and the paths inside
	// them (GroupInventory.Own).
	ReadGroupOwn(ctx context.Context, id extid.StorageID, selection GroupInventory) (map[string]*GroupOwn, error)

	// PublicGCSLocation reads where a public GCS Bucket is kept, with the
	// unsigned binding it is listed with, for the prices of a level of it
	// read live. The caller bounds it with ctx.
	PublicGCSLocation(ctx context.Context, bucket BucketRecord) (BucketLocation, error)
}

// InventoryRepository reads a storage's inventory handle and an
// inventory's record.
type InventoryRepository interface {
	// GetInventoryHandle reads the handle of the storage's inventory in
	// use; false when it has none.
	GetInventoryHandle(ctx context.Context, id extid.StorageID) (InventoryHandleRecord, bool, error)

	// GetInventoryRecord reads the record of the inventory id, or
	// ErrInventoryNotFound when the record holds no such inventory.
	GetInventoryRecord(ctx context.Context, id extid.Payload) (InventoryRecord, error)
}

// OwnFolderRepository writes Varve's own rows.
type OwnFolderRepository interface {
	// WriteOwnFolders registers, in one write transaction, the rows that are
	// due when the Filesystem added holds the home (updateStorage, Varve's
	// folders for inventories), with their keys as the record stands then,
	// and a row's description only when that transaction registered it. It
	// finds the Filesystem of the record's own machine that holds home's
	// directory inside the transaction; when that is not added, it writes
	// nothing and reports false.
	WriteOwnFolders(ctx context.Context, home OwnHome, added extid.StorageID, now time.Time) (bool, error)

	// WriteResourceOwnFolders writes Varve's own rows in one write
	// transaction: it finds the Filesystem of the record's own machine that
	// holds home, an absolute directory, as an address on that machine
	// resolves; reads resource's completed Managed inventories and attached
	// handle when resource is set; and registers the rows plan returns, with
	// their direct tags and attributes, and a row's description only when
	// that transaction registered it. With no such Filesystem it writes
	// nothing and reports false.
	WriteResourceOwnFolders(ctx context.Context, home string, resource *extid.StorageID, plan OwnFolderPlan, now time.Time) (OwnFolderPlace, bool, error)
}

// Repository owns persistence mechanisms and atomic metadata writes.
type Repository interface {
	FilesystemRepository
	BucketRepository
	CloudAccountRepository
	InventoryRepository
	PathRepository
	QueryRepository
	MachineRepository
	OwnFolderRepository
	StorageRemovalRepository
	FiguresRepository
}

// FilesystemRegistration is the normalized result of inspecting one selected directory.
type FilesystemRegistration struct {
	DeclaredLocator string
	CurrentLocator  string
}

// FilesystemInspector validates Filesystem creation without scanning
// descendants, and checks a path on a Filesystem's disk before a write may
// register it.
type FilesystemInspector interface {
	InspectFilesystem(string) (FilesystemRegistration, error)
	SameDirectory(FilesystemRegistration, string) bool

	// LookAtPath walks path one component at a time from the Filesystem's
	// root at locator, follows no symbolic link and reads no contents. It
	// refuses a path that is a symbolic link or has one among its
	// components with INVALID_PATH, and returns path in the spelling the
	// disk returns for each component that exists. A root it cannot open is
	// no refusal: path is returned as given.
	LookAtPath(ctx context.Context, locator, path string) (string, error)
}
