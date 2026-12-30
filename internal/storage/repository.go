// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/usage"
)

// Registration is usage.Registration, one registered path with its direct
// meaning, as the repository reports it.
type Registration = usage.Registration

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
	MachineID    extid.Payload
}

// Error returns a stable message without the machine.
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

// RemoteFilesystemBinding is the protocol binding of a remote or imported
// Filesystem (no attached machine, no local locator, slug always required).
type RemoteFilesystemBinding struct {
	// Protocol is the remote filesystem protocol name: a Swath EntryTree
	// protocol such as "hdfs", or ExternalFilesystemProtocolName ("external").
	Protocol string
	// URI is the canonical URI of the remote or imported filesystem, such as
	// "hdfs://analytics" or "https://opendata.dwd.de", in the one spelling
	// CanonicalRemoteURI gives it.
	URI string
	// Options holds non-secret protocol options persisted in settings JSON.
	Options map[string]string
	// Reader is who reads the remote filesystem ("server" or "client").
	Reader BucketReader
}

// FilesystemRecord is the adapter-neutral persisted Filesystem state.
type FilesystemRecord struct {
	// VolumeID is the observed volume identity, or nil when unavailable.
	VolumeID *VolumeID

	InventoryID *extid.Payload
	ID          extid.Payload
	// Slug is the Filesystem's alias, or nil when a machine Filesystem has none.
	// A remote or imported Filesystem always has a non-nil Slug.
	Slug            *string
	DeclaredLocator string
	CurrentLocator  string
	// Machine is the parent machine, where CurrentLocator is valid.
	// Zero for a remote or imported Filesystem (Remote != nil).
	Machine MachineRef
	// OnRecordMachine reports whether the parent is the record's own machine.
	// Only those Filesystems are found by containment, refresh, or have
	// their marker written. Always false for a remote or imported Filesystem.
	OnRecordMachine bool
	// Remote is non-nil for a remote or imported Filesystem (kind
	// remote_filesystem).
	Remote *RemoteFilesystemBinding
	// LiveListing records whether varve may list the tree live.
	LiveListing bool
	// InventoryRetention is which of its managed inventories it keeps.
	InventoryRetention InventoryRetention
	// MarkerExpected records whether the Filesystem expects its marker at
	// its locator. Always false for a remote or imported Filesystem.
	MarkerExpected bool
	// BootVolumeGroup is where a Mac shows its boot Data volume's
	// Filesystem, nil for every other Filesystem.
	BootVolumeGroup *BootVolumeGroup
	// Attributes are direct container attributes stored on the storage itself.
	Attributes map[string]AttributeValue
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// IsRemote reports whether record is a remote or imported Filesystem rather
// than a disk attached to a machine.
func (record FilesystemRecord) IsRemote() bool {
	return record.Remote != nil
}

// URI returns the Filesystem's URI for display: the remote binding URI for a
// remote/imported Filesystem, or the local current locator for a machine disk.
func (record FilesystemRecord) URI() string {
	if record.Remote != nil {
		return record.Remote.URI
	}
	return record.CurrentLocator
}

// MachinePath is the absolute path the Filesystem is recorded at, as its
// machine spells it. It reports false for a remote/imported Filesystem or a
// locator with no such path.
func (record FilesystemRecord) MachinePath() (string, bool) {
	if record.Remote != nil {
		return "", false
	}
	return storagepath.RecordedMachinePath(record.DeclaredLocator, record.CurrentLocator, record.OnRecordMachine)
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
	Namespace string
	Name      string
	// Options are the options of the Bucket's protocol, as text by the names
	// Swath gives them (BucketProtocol.Options); nil for none.
	Options map[string]string
	// Pricing is what only the price of its objects depends on.
	Pricing BucketPricing
	// HierarchicalNamespace is what the inventory in use says of its Azure
	// storage account (InventoryResult.HierarchicalNamespace). A repository
	// fills it on a read and ignores it on a write.
	HierarchicalNamespace *bool
	// CloudAccount is the cloud account that owns the Bucket; nil for none.
	CloudAccount *extid.Payload
	// CloudAccountAWSProfile is that cloud account's profile, which reads the
	// Bucket when it has none of its own. A repository fills it on a read and
	// ignores it on a write.
	CloudAccountAWSProfile *string
	// Anonymous records that the Bucket is public: every read of it sends
	// no credentials. It is never true beside an option
	// that names a credential or a CloudAccount.
	Anonymous bool
	// LiveListing records whether varve may list the Bucket from its provider.
	LiveListing bool
	// Reader is where the Bucket's reads are made (BucketReader).
	Reader BucketReader
	// InventoryRetention is which of its managed inventories it keeps.
	InventoryRetention InventoryRetention
	// UnreadSettings reports that the stored settings hold one this binary
	// does not know, which a newer binary wrote: the Bucket is shown with
	// the settings it knows, and is neither listed nor changed.
	UnreadSettings bool
	// Attributes are direct container attributes stored on the storage itself.
	Attributes map[string]AttributeValue
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// BucketReader is who makes a Bucket's live reads, its listings, and the first
// measurement of a path registered in it
// (api/v1/spec/api/schemas/Storage.md#reader).
type BucketReader string

const (
	// ReaderClient is a Bucket that only the client that runs the command reads,
	// with its own credentials. It sends the server what it read.
	ReaderClient BucketReader = "client"

	// ReaderServer is a Bucket that only the server reads.
	ReaderServer BucketReader = "server"
)

// OrServer is reader, or ReaderServer for a record that states none.
func (reader BucketReader) OrServer() BucketReader {
	return cmp.Or(reader, ReaderServer)
}

// Valid reports whether reader is one of the readers a Bucket can have.
func (reader BucketReader) Valid() bool {
	return reader == ReaderClient || reader == ReaderServer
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

// AttributeValue is one supported direct attribute value: a string, a sorted
// deduplicated []string (string set), a number (json.Number / float64), or a
// bool.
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

// HasMetadata reports whether path, the registered path state was read of,
// holds a description, a direct tag or an attribute.
func (state MetadataState) HasMetadata(path string) bool {
	if state.Registration.Description != nil || len(state.Registration.Attributes) > 0 {
		return true
	}
	for _, tag := range state.Tags {
		if tag.Path == path {
			return true
		}
	}

	return false
}

// RegistrationKey identifies one registration of a path: the row that a
// write registering an unregistered path creates, until the path is
// unregistered. A store gives each registration a nonzero key that no
// other registration of the record has had or will have, through
// migrations and sequence maintenance too, so a path unregistered and
// registered again has a new key even when the two registrations have the
// same registered_at. A store can back it with a monotonic 64-bit
// sequence or identity that it never resets or reuses. Zero is no
// registration. The key means nothing outside the store that gave it and
// never leaves the server in readable form: a cursor whose page ends at a
// long path carries it encrypted.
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

	Kind     observation.Kind
	Coverage observation.Coverage
	Exact    *ExactRecord
	Stats    *StatsRecord
	// ObservedFrom is the earliest read start contributing to this
	// observation; nil when that start is unknown, which sorts before
	// every dated start. For an observation read from a store's own report,
	// it is the report's current_through time.
	ObservedFrom *time.Time
	ObservedAt   time.Time
	// CurrentThroughAt is the persisted time up to which the observation is
	// taken to be current, computed at publish time via ComputeCurrentThrough.
	// Read via CurrentThrough() to fall back to ComputeCurrentThrough when zero.
	CurrentThroughAt time.Time
	// FromReport is an observation read from a store's own report.
	FromReport            bool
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
	// its version. A later version that carries the figure
	// (InventoryVersionUpdate.KeepsOthers) names itself here.
	WrittenInto *InventoryVersion
}

// CurrentThrough is the time up to which the observation is taken to be
// current: the persisted CurrentThroughAt when set, falling back to
// ComputeCurrentThrough(record.ObservedAt, record.FromReport) when zero.
func (record ObservationRecord) CurrentThrough() time.Time {
	if !record.CurrentThroughAt.IsZero() {
		return record.CurrentThroughAt
	}
	return ComputeCurrentThrough(record.ObservedAt, record.FromReport)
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

// ShownBytes is the measure of a size and an allocation that the current API
// shows (ExactRecord.Bytes, StatsRecord.Bytes): the allocation where there is
// one, else the size, and 0 for neither.
func ShownBytes(size, allocated *int64) int64 {
	switch {
	case allocated != nil:
		return *allocated
	case size != nil:
		return *size
	}
	return 0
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
	// hold when the write commits: a read followed by an unconditional
	// write is insufficient unless the transaction prevents concurrent
	// changes to the path's row and the storage's attachment (for example,
	// by a conditional write, row locks taken before reading, or
	// serializable execution). A record of a kind the storage cannot hold
	// (observation.KindValidFor) is refused, and writes nothing.
	PublishRegistrationObservation(ctx context.Context, id extid.StorageID, path string, claim FirstObservationClaim, record ObservationRecord, replace bool) (bool, error)

	// PublishPassedOverObservation writes record to path as
	// PublishRegistrationObservation does, in one transaction and with
	// the same checks of the registration's key, the generation, an
	// unobserved row or, with replace, one observed no later than
	// record, and the observation's kind (refusing an invalid kind
	// without writing), except that it reads no inventory handle: it
	// writes whatever inventory is attached, or none, and ignores
	// claim's Handle and Attached. With replace it advances the
	// generation. It returns (true, nil) when it wrote, (false, nil)
	// when path still holds claim's registration key but did not
	// qualify (the generation moved, the row is already observed
	// without replace, or with replace its stored observation is newer
	// than record), and (false, ErrRegistrationGone) when that
	// registration key is gone. It is the publication of a first
	// observation that passed the inventory in use over, when no
	// attempted listing supplied a figure and that inventory was
	// replaced under each of its attempts.
	PublishPassedOverObservation(ctx context.Context, id extid.StorageID, path string, claim FirstObservationClaim, record ObservationRecord, replace bool) (bool, error)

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
	//
	// A host's store must keep these rules, by which a client's refresh plan,
	// which publishes once, is given back or stays spent.
	//   - A refusal says that nothing was written. It has a code other than
	//     INTERNAL and UNAVAILABLE. With no code, it is ErrStorageNotFound,
	//     ErrFilesystemNotFound, ErrBucketNotFound, ErrPathRecordNotFound,
	//     ErrInventoryVersionChanged or what PathRead.Settle refused with.
	//   - Any other error says that the read may be published. A store that
	//     cannot tell whether it committed, as when its connection fails or its
	//     context ends during the commit, returns one.
	//   - A store that tries the write again answers a refusal only when no
	//     attempt wrote.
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
	//
	// It first refuses, writing nothing, an update that
	// InventoryVersionUpdate.Check refuses.
	// Its error says of the write what PublishPathRefresh's does. A later attempt
	// that finds update's own version in use, as an earlier one committed it,
	// never answers ErrInventoryVersionChanged.
	PublishInventoryVersion(ctx context.Context, id extid.StorageID, update InventoryVersionUpdate) (PathRefreshResult, error)
}

// FilesystemChildrenSource lists a Filesystem's contents from an open root
// owned by the caller, without persistence.
type FilesystemChildrenSource interface {
	ListFilesystemChildren(context.Context, *os.File, FilesystemContentsRequest) (FilesystemContentsResult, error)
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
	// nothing and reports false. plan may run more than once on transaction
	// retry and must be safe to rerun.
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
