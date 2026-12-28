// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "github.com/varveio/swath/reader"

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

// Provenance combines how an inventory dataset was produced, who vouches for
// its times, and (for ProvenanceStoreReport) its recognized report format.
type Provenance struct {
	Kind         ProvenanceKind
	TimeBasis    TimeBasis
	ReportFormat string
}

// IsStoreReportFormat reports whether format is a recognized Swath
// store-report origin (such as s3-inventory or gcs-insights). Unrecognized
// formats never qualify as ProvenanceStoreReport or acquire report-lag or
// absence authority.
func IsStoreReportFormat(format string) bool {
	switch format {
	case reader.OriginS3Inventory, reader.OriginS3Metadata, reader.OriginGCSInventory, reader.OriginGCSInsights:
		return true
	default:
		return false
	}
}

// Valid reports whether p holds a recognized ProvenanceKind and TimeBasis
// whose ReportFormat agrees with Kind.
func (p Provenance) Valid() bool {
	switch p.Kind {
	case ProvenanceListing, ProvenanceExternal:
		if p.ReportFormat != "" {
			return false
		}
	case ProvenanceStoreReport:
		if !IsStoreReportFormat(p.ReportFormat) {
			return false
		}
	default:
		return false
	}

	switch p.TimeBasis {
	case TimeBasisListing, TimeBasisReport, TimeBasisStated, TimeBasisUnknown:
		return true
	default:
		return false
	}
}

// CanEstablishAbsence reports whether a complete dataset with this provenance
// may treat an unlocated key as absent. Only direct listings with listing
// times and recognized store reports dated by the store itself have that
// authority; external datasets and stated or unknown times never establish
// absence.
func (p Provenance) CanEstablishAbsence() bool {
	if !p.Valid() {
		return false
	}
	switch p.Kind {
	case ProvenanceListing:
		return p.TimeBasis == TimeBasisListing
	case ProvenanceStoreReport:
		return p.TimeBasis == TimeBasisReport
	default:
		return false
	}
}

// UsesStoreReportLag reports whether p is a valid store report whose times
// carry the store-report lag (reportLag).
func (p Provenance) UsesStoreReportLag() bool {
	return p.Valid() && p.Kind == ProvenanceStoreReport && p.TimeBasis == TimeBasisReport
}

// NormalizeProvenance validates an explicit Provenance, or derives one for
// legacy zero-value callers that leave both Kind and TimeBasis empty using
// ReportFormat and timed. It returns false for any unrecognized or
// contradictory combination.
func NormalizeProvenance(p Provenance, timed bool) (Provenance, bool) {
	if p.Kind == "" && p.TimeBasis == "" {
		if p.ReportFormat != "" {
			p.Kind = ProvenanceStoreReport
			if timed {
				p.TimeBasis = TimeBasisReport
			} else {
				p.TimeBasis = TimeBasisUnknown
			}
		} else {
			p.Kind = ProvenanceListing
			if timed {
				p.TimeBasis = TimeBasisListing
			} else {
				p.TimeBasis = TimeBasisUnknown
			}
		}
	}
	if !p.Valid() {
		return Provenance{}, false
	}
	return p, true
}
