// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"time"

	"github.com/varveio/varve/internal/extid"
)

// ReceivedListingTerms holds the request-side terms against which a received
// listing from a drop-off is validated by CheckReceivedListing.
type ReceivedListingTerms struct {
	// ManifestSHA256 is the lowercase hex SHA-256 digest the manifest must match,
	// or empty when any valid digest is accepted.
	ManifestSHA256 string

	// Imported is true when the listing arrived through an imported drop-off
	// (allowing scoped prefixes and store reports).
	Imported bool

	// AllowExternal admits ProvenanceExternal datasets (such as external
	// filesystem listings) when Imported is also true.
	AllowExternal bool

	// MaxBytes is the maximum combined byte size permitted by the drop-off.
	MaxBytes int64

	// Now is the reference wall-clock instant used for future-timestamp checks;
	// zero falls back to time.Now.
	Now time.Time
}

// CheckReceivedListing applies Varve's full received-listing refusal rules
// (digest, provenance, versions, stated-byte limit, storage identity, scope,
// report time, and future timestamps) in contract order.
func CheckReceivedListing(id extid.StorageID, listing ImportedListing, terms ReceivedListingTerms) error {
	nowFn := time.Now
	if !terms.Now.IsZero() {
		fixed := terms.Now
		nowFn = func() time.Time { return fixed }
	}
	imp := InventoryImporter{now: nowFn}
	return imp.refusal(droppedListing(id), listing, listingTerms{
		manifestSHA256: terms.ManifestSHA256,
		imported:       terms.Imported,
		allowExternal:  terms.AllowExternal,
		maxBytes:       terms.MaxBytes,
	})
}

// MapReceivedReadError maps a ListingReader failure from a drop-off listing
// into the contract's INVALID_INVENTORY or UNAVAILABLE *apierr.Error.
func MapReceivedReadError(id extid.StorageID, err error) error {
	return droppedListing(id).unread(err)
}

// DroppedInventoryRefusal builds an INVALID_INVENTORY refusal for a drop-off
// listing of storage id with the given reason and optional extra details.
func DroppedInventoryRefusal(id extid.StorageID, reason InvalidInventoryReason, more map[string]any) error {
	return droppedListing(id).refuseWith(reason, more)
}

// CommitFailureError classifies err into the durable InventoryError recorded
// on a failed committed inventory, reporting whether err was an explicit
// contract refusal.
func CommitFailureError(err error) (InventoryError, bool) {
	return commitFailure(err)
}

// CheckCreateJoin decides whether an incoming createInventory request joins
// active (returning active, false, nil) or conflicts with it (returning
// INVENTORY_IN_PROGRESS).
func CheckCreateJoin(active InventoryRecord, isReport bool, reportRequestKey string) (InventoryRecord, bool, error) {
	var incoming *preparedReport
	if isReport {
		incoming = &preparedReport{requestKey: reportRequestKey}
	}
	return joinOrConflict(active, incoming)
}

// CheckCommitRepeat validates a repeated commitInventory call against the
// inventory previously recorded for the same drop-off handle, refusing a
// mismatched manifest digest with INVALID_INVENTORY (digest_mismatch).
func CheckCommitRepeat(id extid.StorageID, recorded InventoryRecord, request InventoryCommitRequest) (Received, error) {
	return repeatOf(id, recorded, request)
}

// CheckCommitJoin decides whether an incoming commitInventory row joins active
// or conflicts with it (returning INVENTORY_IN_PROGRESS).
func CheckCommitJoin(row PendingCommit, active InventoryRecord) (Received, error) {
	return joinCommit(row, active)
}

// CheckReportLocation enforces Placement's report-location authorization rules
// for formatName and canonical report source location.
func CheckReportLocation(placement Placement, formatName, location string) error {
	return placement.checkReportLocation(formatName, location)
}

// KeptUnusedReceived is the maximum number of completed unused received
// inventories retained per origin after a commit when retention is not
// RetentionAll.
const KeptUnusedReceived = keptUnusedReceived

// FiguresConflict builds the contract's INVENTORY_CONFLICT error for a
// FiguresChangedError encountered while analyzing expected inventory of id.
func FiguresConflict(id extid.StorageID, expected extid.Payload, changed *FiguresChangedError) error {
	return figuresConflict(id, expected, changed)
}

// AnalysisInProgressError builds the contract's INVENTORY_IN_PROGRESS error
// when storage id already has an active analysis of inventory with different
// options or for a different inventory.
func AnalysisInProgressError(id extid.StorageID, inventory extid.Payload) error {
	return analysisInProgress(id, inventory)
}
