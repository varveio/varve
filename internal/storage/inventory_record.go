// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// InventoryStatus is where an inventory's listing is: three statuses are
// active, while the storage is being listed, and four have ended.
type InventoryStatus string

// The seven statuses of an inventory.
const (
	InventoryPending     InventoryStatus = "pending"
	InventoryRunning     InventoryStatus = "running"
	InventoryCanceling   InventoryStatus = "canceling"
	InventoryCompleted   InventoryStatus = "completed"
	InventoryFailed      InventoryStatus = "failed"
	InventoryCanceled    InventoryStatus = "canceled"
	InventoryInterrupted InventoryStatus = "interrupted"
)

// Valid reports whether status is one of the seven.
func (status InventoryStatus) Valid() bool {
	switch status {
	case InventoryPending, InventoryRunning, InventoryCanceling,
		InventoryCompleted, InventoryFailed, InventoryCanceled, InventoryInterrupted:
		return true
	}
	return false
}

// Active reports whether the storage is being listed in this status.
func (status InventoryStatus) Active() bool {
	return status == InventoryPending || status == InventoryRunning || status == InventoryCanceling
}

// Listing reports whether the lister reports progress in this status.
func (status InventoryStatus) Listing() bool {
	return status == InventoryRunning || status == InventoryCanceling
}

// InterruptionReason records why a managed inventory attempt stopped.
type InterruptionReason string

// Causes of an interrupted inventory attempt.
const (
	InterruptionStopped       InterruptionReason = "stopped"
	InterruptionFolderInUse   InterruptionReason = "folder_in_use"
	InterruptionNetwork       InterruptionReason = "network"
	InterruptionTimeout       InterruptionReason = "timeout"
	InterruptionDisk          InterruptionReason = "disk"
	InterruptionConfiguration InterruptionReason = "configuration"
	InterruptionProcessLost   InterruptionReason = "process_lost"
	InterruptionUnknown       InterruptionReason = "unknown"
)

// InventoryOwnership says whose an inventory's files are.
type InventoryOwnership string

// The three ownerships. A managed listing is one Varve's lister made, and the
// only one it vouches for. An external one was made elsewhere and stays where
// it is. A received one was sent, and Varve keeps it in the record.
const (
	InventoryManaged  InventoryOwnership = "managed"
	InventoryExternal InventoryOwnership = "external"
	InventoryReceived InventoryOwnership = "received"
)

// InRecord reports whether the inventory's files are Varve's, kept under its
// home and deleted with the inventory.
func (ownership InventoryOwnership) InRecord() bool {
	return ownership == InventoryManaged || ownership == InventoryReceived
}

// InventoryOrigin says who made an inventory's listing, and whether for
// that inventory. It never changes.
type InventoryOrigin string

// The three origins: the server listed the storage, a client listed it to
// make the inventory, or the listing existed already.
const (
	OriginServer   InventoryOrigin = "server"
	OriginClient   InventoryOrigin = "client"
	OriginImported InventoryOrigin = "imported"
)

// InventoryCoverage is whether a listing left anything of its storage out.
type InventoryCoverage string

// The two coverages of a listing's result.
const (
	InventoryCoverageFull      InventoryCoverage = "full"
	InventoryCoverageTruncated InventoryCoverage = "truncated"
)

// InventoryStorageMatch is how an imported listing was found to be of its
// storage, when that was by less than the storage's whole identity; the
// zero value is a listing that settled the whole identity, and every
// managed inventory.
type InventoryStorageMatch string

// InventoryMatchedByName is a listing of an S3 bucket that records no
// partition and no endpoint, matched to the Bucket by its provider and
// bucket name (*A listing of an S3 bucket* in api/v1/spec/api/commitInventory-checks.md).
const InventoryMatchedByName InventoryStorageMatch = "name_only"

// ErrInventoryNotFound reports an inventory ID the record has no row for.
var ErrInventoryNotFound = errors.New("inventory not found")

// InventoryStage is the phase of a pending inventory.
type InventoryStage string

// InventoryStageStarting marks an attempt whose lister is starting.
const InventoryStageStarting InventoryStage = "starting"

// InventoryRecord is one inventory from the record. The server decides
// which fields the status admits, since the record does not tie its
// columns to the status. A lister may add current workspace facts to it.
type InventoryRecord struct {
	ID                 extid.Payload
	StorageID          extid.StorageID
	Ownership          InventoryOwnership
	Origin             InventoryOrigin
	Status             InventoryStatus
	Stage              InventoryStage
	InterruptionReason InterruptionReason

	// InUse is true when the storage names this inventory as the one in
	// use; the two are read together.
	InUse bool

	// Location is where the listing's files are, nil for a managed row
	// that records none: its folder is then the one its IDs name.
	Location    *string
	ScopePrefix *string
	Anonymous   bool

	// ImportedFrom is where an imported listing was before Varve copied it, nil
	// when the client did not say.
	ImportedFrom *string

	// CommittedManifestSHA256 is the hex SHA-256 of the manifest as it was
	// committed, empty for a listing the server made. A refresh changes Result's,
	// and not this one.
	CommittedManifestSHA256 string

	// CommitKey names the drop-off that a received inventory was committed from
	// (CommitKey), while it is active and once it is completed.
	CommitKey string

	// StorageMatch is how the imported listing or managed report was found
	// to be of the storage, recorded at import or settlement; empty for
	// every other inventory.
	StorageMatch InventoryStorageMatch

	// ReportFormat is the report format name for a report inventory
	// (including active, failed, interrupted or canceled managed report
	// conversions), empty for a direct listing.
	ReportFormat string

	// ReportRequestKey is the canonical SHA-256 key of an active pinned
	// managed report conversion; empty for live listings, unpinned reports,
	// and settled rows.
	ReportRequestKey string

	CreatedAt         time.Time
	Attempt           *int64
	AttemptStartedAt  *time.Time
	FinishedAt        *time.Time
	CancelRequestedAt *time.Time

	Progress    *InventoryProgress
	Result      *InventoryResult
	StoredBytes *int64

	// Supervised and ResumeReason describe the workspace when it was read.
	Supervised   *bool
	ResumeReason InventoryResumeReason

	// Deleted are the inventories that retention, or the cap on unused copies,
	// deleted when this process settled or committed this one: empty for none,
	// and nil when that is not known.
	Deleted []extid.Payload

	// Analysis is the last analysis that this process made of the inventory, nil
	// for none.
	Analysis *AnalysisState

	// ListingError is why the listing failed; nil when the row holds none.
	ListingError *InventoryError

	// UseError is why the inventory was not put in use; nil when the row
	// holds none.
	UseError *InventoryError
}

// InventoryProgress is the latest report of the current attempt.
type InventoryProgress struct {
	// RetainedEntryCount is the number carried forward, or nil when unknown.
	RetainedEntryCount *int64

	EntryCount     int64
	SizeBytes      *int64
	AllocatedBytes *int64
	UpdatedAt      time.Time
	Phase          InventoryProgressPhase
}

// InventoryResult is what a completed listing holds. ManifestSHA256 is
// the hex SHA-256 of its manifest.
type InventoryResult struct {
	// VolumeID is the observed volume identity, or nil when unavailable.
	VolumeID *VolumeID

	// UnreadEntriesOnly counts unread entries when they alone truncated coverage.
	UnreadEntriesOnly *int64

	Coverage          InventoryCoverage
	FileCount         *int64
	SizeBytes         *int64
	AllocatedBytes    *int64
	ListingStartedAt  *time.Time
	ListingFinishedAt time.Time
	// ReportFormat is the kind of store's own report the inventory was
	// converted from, and empty for a listing. The listing times of a report
	// are both the time it states.
	ReportFormat string
	// HierarchicalNamespace is whether the Azure storage account listed has a
	// hierarchical namespace, and nil when the listing does not say.
	HierarchicalNamespace *bool
	ManifestSHA256        string
	LeftOut
}

// IsReport reports whether record is a provider report inventory or managed
// report conversion (in any status).
func (record InventoryRecord) IsReport() bool {
	return record.ReportFormat != "" || record.Result.FromReport()
}

// FromReport reports whether the inventory is a store's own report.
// A nil result is none.
func (result *InventoryResult) FromReport() bool { return result != nil && result.ReportFormat != "" }

// CurrentThrough is the time up to which the inventory is taken to be current.
func (result *InventoryResult) CurrentThrough() time.Time {
	return CurrentThrough(result.ListingFinishedAt, result.FromReport())
}

// SizesSummed reports whether the result's lengths are summed. An import
// of a whole Bucket listing in an object store counts the objects and
// leaves their lengths unread until an inventory analysis sums them: its
// size is unknown and it counts no file unsized, which a sum never leaves,
// since a size that is unknown where there are files counts every one
// (observation.Known).
func (result InventoryResult) SizesSummed() bool {
	return result.SizeBytes != nil || result.FileCount == nil || *result.FileCount == 0 || result.UnsizedFiles > 0
}

// InventoryError is a refusal or failure recorded on an inventory: the
// contract's code and its details. Its message is never stored; it is
// written from the code and details when the error is shown, so nothing a
// listing or an adapter said reaches it as free text.
type InventoryError struct {
	Code    string
	Details map[string]any
}

// storedInventoryError is the JSON a record stores an InventoryError as.
type storedInventoryError struct {
	Code    string         `json:"code"`
	Details map[string]any `json:"details"`
}

// StoredListingError is the JSON a record stores of a failed settlement's
// ListingError, nil for a settlement of any other status. A failed one
// without an error, or whose error has no code, is refused.
func (settlement ListingSettlement) StoredListingError() ([]byte, error) {
	if settlement.Status != InventoryFailed {
		return nil, nil
	}
	return StoredInventoryFailure(settlement.ListingError)
}

// StoredInventoryFailure is the JSON a record stores of failure, why an
// inventory failed. One that is nil or has no code is refused.
func StoredInventoryFailure(failure *InventoryError) ([]byte, error) {
	if failure == nil || failure.Code == "" {
		return nil, errors.New("a failed inventory settlement needs a listing error with a code")
	}
	return json.Marshal(storedInventoryError{Code: failure.Code, Details: failure.Details})
}

// ListingErrorOf is why the listing of an inventory of status failed, read
// from stored, StoredListingError's JSON, nil for none. A failed inventory
// must hold one.
func ListingErrorOf(status InventoryStatus, stored []byte) (*InventoryError, error) {
	if stored == nil {
		if status == InventoryFailed {
			return nil, errors.New("database contains a failed inventory without a listing error")
		}
		return nil, nil
	}
	var failure storedInventoryError
	if err := json.Unmarshal(stored, &failure); err != nil || failure.Code == "" {
		return nil, fmt.Errorf("database contains an invalid inventory listing error: %v", err)
	}
	return &InventoryError{Code: failure.Code, Details: failure.Details}, nil
}

// InventoryFilter selects the inventories of a list: of one storage, or
// of all when Storage is nil, and in any of the selected statuses, or
// in all statuses when Status is empty.
type InventoryFilter struct {
	Storage *extid.StorageID
	Status  InventoryStatusSelection
}

// InventoryStatusSelection encodes sorted, unique, validated status names
// separated by commas for the inventory query and its cursor.
type InventoryStatusSelection string

// InventoryKey is where a page of inventories ends, in their order: the
// time the last one was recorded and its ID.
type InventoryKey struct {
	CreatedAt time.Time
	ID        extid.Payload
}

// ManifestDigest is the contract's form of a manifest's hex SHA-256.
func ManifestDigest(sha256 string) string {
	return "sha256:" + sha256
}
