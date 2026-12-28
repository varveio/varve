// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"time"

	"github.com/varveio/swath/reader"
)

// TimeComparison is the ordering of two instants, or TimeUnknown when either
// instant is absent.
type TimeComparison int

const (
	// TimeUnknown means at least one instant is absent.
	TimeUnknown TimeComparison = iota
	// TimeEarlier means the first instant is strictly before the second.
	TimeEarlier
	// TimeEqual means both instants represent the same point in time.
	TimeEqual
	// TimeLater means the first instant is strictly after the second.
	TimeLater
)

// String returns the name of the comparison outcome.
func (c TimeComparison) String() string {
	switch c {
	case TimeUnknown:
		return "unknown"
	case TimeEarlier:
		return "earlier"
	case TimeEqual:
		return "equal"
	case TimeLater:
		return "later"
	default:
		return "invalid"
	}
}

// CompareTimes compares a and b, either of which may be nil (absent). It
// answers TimeUnknown when either is nil, TimeEarlier when a is before b,
// TimeEqual when they represent the same instant, and TimeLater when a is
// after b.
//
// The function compares; each caller states its own policy for equal and
// unknown times.
func CompareTimes(a, b *time.Time) TimeComparison {
	if a == nil || b == nil {
		return TimeUnknown
	}
	if a.Before(*b) {
		return TimeEarlier
	}
	if a.After(*b) {
		return TimeLater
	}
	return TimeEqual
}

// ProvenanceKind classifies how an inventory dataset was produced.
type ProvenanceKind string

const (
	// ProvenanceListing is a listing made directly from the storage.
	ProvenanceListing ProvenanceKind = "listing"
	// ProvenanceStoreReport is a dataset converted from a store's own
	// inventory or metadata report (such as s3-inventory or gcs-insights).
	ProvenanceStoreReport ProvenanceKind = "store_report"
	// ProvenanceExternal is a dataset imported from an external listing,
	// snapshot image, or unknown non-store-report origin.
	ProvenanceExternal ProvenanceKind = "external"
)

// TimeBasis classifies who vouches for a dataset's recorded times.
type TimeBasis string

const (
	// TimeBasisListing is a listing window recorded directly by Swath.
	TimeBasisListing TimeBasis = "listing"
	// TimeBasisReport is a time stated by a store's own report.
	TimeBasisReport TimeBasis = "report"
	// TimeBasisStated is a time stated by a caller or external tool and not
	// verified against the storage or a store report.
	TimeBasisStated TimeBasis = "stated"
	// TimeBasisUnknown means the dataset has no usable time basis.
	TimeBasisUnknown TimeBasis = "unknown"
)

// IsKnownStoreReportFormat reports whether format is a recognized Swath
// store-report origin (such as s3-inventory or gcs-insights). Unrecognized
// formats never qualify as ProvenanceStoreReport or acquire report-lag or
// absence authority.
func IsKnownStoreReportFormat(format string) bool {
	switch format {
	case reader.OriginS3Inventory, reader.OriginS3Metadata, reader.OriginGCSInventory, reader.OriginGCSInsights:
		return true
	default:
		return false
	}
}

// CanEstablishAbsence reports whether a complete dataset with this provenance
// and time basis may treat an unlocated key as absent. Only direct listings
// with listing times and store reports dated by the store itself have that
// authority; external datasets and stated or unknown times never establish
// absence.
func CanEstablishAbsence(kind ProvenanceKind, basis TimeBasis) bool {
	switch kind {
	case ProvenanceListing:
		return basis == TimeBasisListing
	case ProvenanceStoreReport:
		return basis == TimeBasisReport
	default:
		return false
	}
}

// reportLag is how long before the time it states a store's own report is
// taken to be complete: it can lack writes and deletes of that time. No store
// gives a bound, so this is Varve's choice.
const reportLag = 48 * time.Hour

// ComputeCurrentThrough is the time up to which figures dated at are taken to
// be current at publish time: at itself for live and listing observations, and
// reportLag earlier for a store's own report.
func ComputeCurrentThrough(at time.Time, fromReport bool) time.Time {
	return CurrentThrough(at, fromReport)
}

// CurrentThrough is the time up to which figures dated at are taken to be
// current: at itself for what was read from the storage, live or by a listing,
// and an earlier time for what comes from a store's own report. Which of two
// figures is newer, and whether a path was registered after one, is always
// decided by it. The date shown, sorted and queried is at.
func CurrentThrough(at time.Time, fromReport bool) time.Time {
	if !fromReport || at.IsZero() {
		return at
	}
	return at.Add(-reportLag)
}

// CurrentThroughForBasis is the time up to which figures dated at with basis
// are taken to be current: reportLag earlier only for a store's own report
// (TimeBasisReport), and at itself otherwise.
func CurrentThroughForBasis(at time.Time, basis TimeBasis) time.Time {
	return CurrentThrough(at, basis == TimeBasisReport)
}

// CurrentThroughPtr is CurrentThrough of a time that can be absent (nil).
func CurrentThroughPtr(at *time.Time, fromReport bool) *time.Time {
	if at == nil {
		return nil
	}
	return new(CurrentThrough(*at, fromReport))
}
