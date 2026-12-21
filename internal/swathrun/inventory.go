// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package swathrun holds the types an inventory's swath evidence and the
// record's older reader still use. It owns no lifecycle:
// storage.InventoryLister creates, supervises, settles, cancels and resumes
// an inventory, with the seven statuses of storage.InventoryStatus.
//
// Two kinds of consumer remain. The swath evidence types (Outcome, Folder,
// Sample, Manifest, DatasetSize) and RecordableTime serve internal/swathlist
// and internal/service, which read a run folder's report and manifest into
// storage's listing outcome. The record types (Inventory, Status and the
// vocabulary they carry) are what sqlite.Store's GetInventory and
// ListAllInventories decode for their sole caller, the one-off record
// conversion probe.
//
// Nothing here opens a database, a file descriptor or a process.
package swathrun

import (
	"errors"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// Status is an inventory's status in the retired nine-status lifecycle,
// as the record's engine_status column keeps it. Only the older reader
// decodes it for the record conversion probe. The current lifecycle's
// seven statuses are storage.InventoryStatus.
type Status string

// The nine retired statuses. The first five were active, the last four
// settled.
const (
	Requested   Status = "requested"
	Starting    Status = "starting"
	Running     Status = "running"
	Importing   Status = "importing"
	Canceling   Status = "canceling"
	Interrupted Status = "interrupted"
	Failed      Status = "failed"
	Canceled    Status = "canceled"
	Completed   Status = "completed"
)

// Statuses lists every retired status, active ones first. The record
// conversion probe selects every inventory with it.
var Statuses = []Status{Requested, Starting, Running, Importing, Canceling, Interrupted, Failed, Canceled, Completed}

// ActiveStatuses lists the retired lifecycle's active statuses. Nothing
// outside this package uses it.
var ActiveStatuses = []Status{Requested, Starting, Running, Importing, Canceling}

// ResumeReason says why an interrupted inventory can or cannot resume.
type ResumeReason string

// The resume reasons. Only Resumable and NotStarted can resume.
const (
	Resumable        ResumeReason = "resumable"
	NotStarted       ResumeReason = "not_started"
	NotResumable     ResumeReason = "not_resumable"
	WorkspaceMissing ResumeReason = "workspace_missing"
)

// AuthMode is how every attempt of an inventory authenticates to the
// provider.
type AuthMode string

// The auth modes. AuthSigned lists with the process's ambient credentials;
// AuthAnonymous sends none, for a public Bucket.
const (
	AuthSigned    AuthMode = "signed"
	AuthAnonymous AuthMode = "anonymous"
)

// ErrorClass is the closed list of failures behind a settled status.
type ErrorClass string

// The error classes.
const (
	ErrorAuth          ErrorClass = "auth"
	ErrorConfiguration ErrorClass = "configuration"
	ErrorNotFound      ErrorClass = "not_found"
	ErrorNetwork       ErrorClass = "network"
	ErrorTimeout       ErrorClass = "timeout"
	ErrorDisk          ErrorClass = "disk"
	ErrorMemory        ErrorClass = "memory"
	ErrorStuck         ErrorClass = "stuck"
	ErrorUpload        ErrorClass = "upload"
	ErrorUnknown       ErrorClass = "unknown"
	ErrorIncomplete    ErrorClass = "incomplete"
)

// Phase is the engine phase of a progress sample.
type Phase string

// The progress phases.
const (
	PhaseListing    Phase = "listing"
	PhaseDraining   Phase = "draining"
	PhasePublishing Phase = "publishing"
	PhaseFinished   Phase = "finished"
)

// Coverage is what a result achieved.
type Coverage string

// The coverages.
const (
	CoverageFull      Coverage = "full"
	CoverageTruncated Coverage = "truncated"
)

// ArtifactState is the recorded availability of a result's dataset.
type ArtifactState string

// The artifact states the open server records.
const (
	ArtifactAvailable ArtifactState = "available"
	ArtifactArchived  ArtifactState = "archived"
	ArtifactDeleted   ArtifactState = "deleted"
)

// Ref names one inventory of one storage resource.
type Ref struct {
	StorageID extid.StorageID
	ID        extid.Payload
}

// AttemptRef names one attempt of one inventory.
type AttemptRef struct {
	Ref
	Attempt int64
}

// DatasetOwnership says whose files an inventory's dataset is.
type DatasetOwnership string

// The dataset ownerships. Managed datasets are varve's own files, which a
// listing writes; an External dataset stays where it was imported from, and
// varve never writes, moves or deletes it.
const (
	Managed  DatasetOwnership = "managed"
	External DatasetOwnership = "external"
)

// Inventory is one inventory as the older reader (sqlite.Store's
// GetInventory and ListAllInventories) decodes it from the record, for the
// record conversion probe. storage.InventoryLister reads and writes the
// current record as storage.InventoryRecord.
type Inventory struct {
	Ref

	// Sequence orders inventories by request; it is never public.
	Sequence int64

	Status Status

	// Attempt is the current attempt's number, from 1; zero for an
	// imported inventory, which has no attempts.
	Attempt int64

	// RequestedAt is set on a requested inventory and ImportedAt on an
	// imported one.
	RequestedAt       *time.Time
	ImportedAt        *time.Time
	AttemptAcceptedAt *time.Time
	SettledAt         *time.Time
	CancelRequestedAt *time.Time

	// AuthMode is the access mode the inventory was requested with, which
	// every attempt lists with; empty for an imported inventory.
	AuthMode AuthMode

	// Ownership is whose files the dataset is. Location is an imported
	// dataset's location: an External one's, or a Managed one's adopted in
	// place from varve's own store; it is empty for a requested inventory,
	// whose run folder the Workspace locates. A read exposes it only for an
	// External inventory (ExposedLocation). Snapshot is an External remote
	// dataset's recorded pins in an attached handle's encoding, and empty
	// otherwise.
	Ownership DatasetOwnership
	Location  string
	Snapshot  []byte

	// ScopePrefix is the prefix an imported listing of one prefix covers;
	// empty means the whole resource.
	ScopePrefix string

	// LaunchOptions are the user's swath options a fresh launch repeats;
	// Resupply names the omitted ones resume must be given again.
	LaunchOptions []string
	Resupply      []string

	// PredecessorAttemptID and SwathAttemptID match progress samples to
	// the current attempt; empty means none.
	PredecessorAttemptID string
	SwathAttemptID       string
	Progress             *Progress

	ResumeReason  ResumeReason
	ErrorClass    ErrorClass
	ErrorReason   string
	EngineOutcome *Outcome
	Result        *Result
	UseError      string

	// Supervised is derived for an active inventory from the locks: true
	// while a varve process supervises it, false while only its child
	// still writes. Nil when not reported.
	Supervised *bool

	// InUse is derived from the attached handle: whether reads use this
	// result now. Nil when not reported.
	InUse *bool

	// DatasetBytes is derived for a settled Managed inventory with a result:
	// the space on disk its manifest records for the dataset (Result's
	// DatasetBytes). Nil when not reported.
	DatasetBytes *int64
}

// Progress is the current attempt's latest accepted sample.
type Progress struct {
	Phase             Phase
	EntriesListed     int64
	EntriesRetained   *int64
	ObjectBytesListed *int64
	AsOf              time.Time
}

// Result is a completed inventory's result.
type Result struct {
	Coverage        Coverage
	ObjectCount     *int64
	TotalBytes      *int64
	ObservedFrom    *time.Time
	ObservedThrough time.Time
	ManifestSHA256  string

	// DatasetBytes is the dataset's space on disk as its manifest records
	// it: the parts' bytes plus the manifest file's own size. Nil when the
	// manifest does not record every part's size.
	DatasetBytes *int64

	ArtifactState ArtifactState
}

// Outcome is an attempt's outcome in swath's vocabulary: its report's
// outcome class, cause and resumable flag. internal/swathlist reads it from
// a run folder, and internal/service maps it to storage.ListingOutcome.
type Outcome struct {
	Class     string `json:"class"`
	Cause     string `json:"cause,omitempty"`
	Resumable bool   `json:"resumable"`

	// OutputOwned is true when swath stopped because another process owns
	// the run folder; swath's report gives it no cause of its own, so the
	// Workspace that reads the report decides it.
	OutputOwned bool `json:"output_owned,omitempty"`

	// Message is swath's error message, if any.
	Message string `json:"message,omitempty"`
}

// Errors of the retired lifecycle's record. The older reader still
// reports ErrNotFound; nothing outside this package uses the other two.
var (
	// ErrNotFound reports that the resource has no such inventory.
	ErrNotFound = errors.New("inventory not found")

	// ErrLiveExists reports that the resource already has an active
	// inventory, so an insert or resume would break the one-live rule.
	ErrLiveExists = errors.New("storage resource already has an active inventory")

	// ErrChanged reports that a conditional write found the row changed.
	ErrChanged = errors.New("inventory changed")
)

// RecordableTime reports whether a time taken from a dataset's manifest can
// be recorded: the record keeps times to the microsecond as RFC 3339 text,
// which carries only the years 1 to 9999 in UTC, and reads the zero time as
// absent. A manifest time outside those years, or one the cut to the
// microsecond leaves at the zero time, is read as absent.
func RecordableTime(value time.Time) bool {
	year := value.UTC().Year()
	return !value.Truncate(time.Microsecond).IsZero() && year >= 1 && year <= 9999
}
