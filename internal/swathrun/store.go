// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathrun

import (
	"time"

	"github.com/varveio/varve/internal/storage"
)

// ImportedInventory is an imported inventory's row: completed and settled
// when imported, with its result and the use error that kept it out of use,
// if any. Location is where the dataset is: an External one's, or a Managed
// one's adopted in place from varve's own store. ScopePrefix is the prefix
// a listing of one prefix covers, empty for the whole resource. Snapshot is
// an External remote dataset's recorded pins, and empty otherwise.
type ImportedInventory struct {
	Ref
	Ownership   DatasetOwnership
	ImportedAt  time.Time
	Location    string
	ScopePrefix string
	Snapshot    []byte
	Result      Result
	UseError    string
}

// Publication puts a result in use: Handle replaces the resource's attached
// handle, and a nil RefreshFrom keeps an existing handle's preference, or
// stores the default for a new one.
type Publication struct {
	Handle      storage.InventoryHandleRecord
	RefreshFrom *storage.RefreshFrom
}

// NewInventory is a requested inventory's first row.
type NewInventory struct {
	Ref
	Status        Status
	Attempt       int64
	RequestedAt   time.Time
	AuthMode      AuthMode
	LaunchOptions []string
	Resupply      []string
}

// AllListQuery selects one page of every resource's inventories.
// AfterSequence zero starts at the newest.
type AllListQuery struct {
	Statuses      []Status
	AfterSequence int64
	Limit         int
}

// Settlement is the publication of a settled status. It applies only while
// the row is at Attempt, has a status in From, and has cancellation intent
// recorded exactly when CancelSeen.
type Settlement struct {
	Attempt    AttemptRef
	From       []Status
	CancelSeen bool

	Status        Status
	SettledAt     time.Time
	ResumeReason  ResumeReason
	ErrorClass    ErrorClass
	ErrorReason   string
	EngineOutcome *Outcome
	Result        *Result
	UseError      string

	// Handle, when set, replaces the resource's attached inventory handle
	// in the same transaction, with RefreshFrom as a Publication's.
	Handle      *storage.InventoryHandleRecord
	RefreshFrom *storage.RefreshFrom
}
