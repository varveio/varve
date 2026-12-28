// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"context"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/storage"
)

// reportUnnamed is the format of a store report whose manifest names none.
const reportUnnamed = "unknown"

// Provenance describes how a dataset was produced, who vouches for its times,
// and whether a complete read of it may establish key absence.
type Provenance struct {
	Kind                storage.ProvenanceKind
	TimeBasis           storage.TimeBasis
	CanEstablishAbsence bool

	// ReportFormat is the store report format (such as s3-inventory) when
	// Kind is storage.ProvenanceStoreReport, and empty otherwise.
	ReportFormat string
}

// ProvenanceOf classifies metadata's provenance, time basis, and absence
// authority without treating external datasets or stated times as lagging
// store reports.
func ProvenanceOf(metadata reader.Metadata) Provenance {
	isListing := metadata.Origin == nil && metadata.SourceTime == nil && (metadata.Coverage == nil || metadata.Coverage.Consistency == nil)
	if isListing {
		basis := storage.TimeBasisUnknown
		if metadata.Coverage != nil && metadata.Coverage.ListingStartedAt != nil && metadata.Coverage.ListingFinishedAt != nil {
			basis = storage.TimeBasisListing
		}
		return Provenance{
			Kind:                storage.ProvenanceListing,
			TimeBasis:           basis,
			CanEstablishAbsence: storage.CanEstablishAbsence(storage.ProvenanceListing, basis),
		}
	}

	basis := sourceTimeBasis(metadata.SourceTime)
	originKind := metadata.OriginKind()

	kind := storage.ProvenanceExternal
	switch {
	case knownStoreReportOrigin(originKind):
		kind = storage.ProvenanceStoreReport
	case knownExternalOrigin(originKind):
		kind = storage.ProvenanceExternal
	case basis == storage.TimeBasisReport:
		kind = storage.ProvenanceStoreReport
	}

	var reportFormat string
	if kind == storage.ProvenanceStoreReport {
		reportFormat = originKind
		if reportFormat == "" {
			reportFormat = reportUnnamed
		}
	}

	return Provenance{
		Kind:                kind,
		TimeBasis:           basis,
		CanEstablishAbsence: storage.CanEstablishAbsence(kind, basis),
		ReportFormat:        reportFormat,
	}
}

func knownStoreReportOrigin(kind string) bool {
	switch kind {
	case reader.OriginS3Inventory, reader.OriginS3Metadata, reader.OriginGCSInventory, reader.OriginGCSInsights:
		return true
	default:
		return false
	}
}

func knownExternalOrigin(kind string) bool {
	switch kind {
	case reader.OriginListing, reader.OriginHDFSImage:
		return true
	default:
		return false
	}
}

func sourceTimeBasis(st *reader.SourceTime) storage.TimeBasis {
	if st == nil || st.At == nil || st.Basis == nil {
		return storage.TimeBasisUnknown
	}
	switch *st.Basis {
	case reader.SourceTimeReport:
		return storage.TimeBasisReport
	case reader.SourceTimeStated:
		return storage.TimeBasisStated
	default:
		// Swath treats any unrecognized SourceTime.Basis as a stated time.
		return storage.TimeBasisStated
	}
}

// ReportFormat is the kind of store's own report that the dataset of metadata
// was converted from, such as s3-inventory, and empty for a direct listing or
// an external dataset.
func ReportFormat(metadata reader.Metadata) string {
	return ProvenanceOf(metadata).ReportFormat
}

// ReadTimes are when the listing of metadata began and ended, and for a
// dataset not made by a listing both the source time it states. Each is nil
// when the manifest does not say.
func ReadTimes(metadata reader.Metadata) (started, finished *time.Time) {
	if ProvenanceOf(metadata).Kind != storage.ProvenanceListing {
		if metadata.SourceTime == nil {
			return nil, nil
		}
		return metadata.SourceTime.At, metadata.SourceTime.At
	}
	if metadata.Coverage == nil {
		return nil, nil
	}
	return metadata.Coverage.ListingStartedAt, metadata.Coverage.ListingFinishedAt
}

// reportInventory is the inventory of a converted store report. Swath proves
// no key absent by a report, since it can lack recent changes. Varve allows
// for those by the time it takes a report to be current through
// (storage.CurrentThrough), so here a store report with report-backed time
// authority that holds everything its source gave answers as a listing that
// read everything does.
type reportInventory struct {
	Inventory
	at *time.Time
}

// openReport is inventory, or for a converted store report with absence
// authority that holds all of its source's rows its reportInventory.
func openReport(inventory Inventory, metadata reader.Metadata) Inventory {
	provenance := ProvenanceOf(metadata)
	if provenance.Kind != storage.ProvenanceStoreReport || !provenance.CanEstablishAbsence || !ReadEverything(metadata.Coverage) {
		return inventory
	}
	_, at := ReadTimes(metadata)
	return reportInventory{Inventory: inventory, at: at}
}

func (inventory reportInventory) evidence(evidence listing.Evidence) listing.Evidence {
	evidence.Started, evidence.Finished, evidence.Unlocated = inventory.at, inventory.at, new(int64(0))
	return evidence
}

// state is what is at a key: one that is unknown for no reason but the
// report's lag is absent from the report.
func (inventory reportInventory) state(state listing.LookupState, reason error) listing.LookupState {
	if state == listing.LookupUnknown && reason == nil {
		return listing.LookupAbsent
	}
	return state
}

func (inventory reportInventory) Page(ctx context.Context, request listing.PageRequest) (listing.Page, error) {
	page, err := inventory.Inventory.Page(ctx, request)
	page.Evidence = inventory.evidence(page.Evidence)
	return page, err
}

func (inventory reportInventory) Lookup(ctx context.Context, key []byte) (listing.LookupResult, error) {
	found, err := inventory.Inventory.Lookup(ctx, key)
	found.State, found.Evidence = inventory.state(found.State, found.Reason), inventory.evidence(found.Evidence)
	return found, err
}

func (inventory reportInventory) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	summary, err := inventory.Inventory.Walk(ctx, request, emit)
	summary.Complete, summary.Evidence = err == nil && summary.Unread == 0, inventory.evidence(summary.Evidence)
	return summary, err
}

func (inventory reportInventory) Summarize(ctx context.Context, targets []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	summaries, evidence, err := inventory.Inventory.Summarize(ctx, targets, options)
	for i := range summaries {
		summary := &summaries[i]
		summary.State = inventory.state(summary.State, summary.Reason)
		// The root is no entry, so its state is never known.
		summary.Complete = summary.State != listing.LookupUnknown || len(targets[i].Key) == 0
		summary.Evidence = inventory.evidence(summary.Evidence)
	}
	return summaries, inventory.evidence(evidence), err
}
