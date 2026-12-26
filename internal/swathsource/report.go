// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"context"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
)

// reportUnnamed is the format of a report whose manifest names none.
const reportUnnamed = "unknown"

// ReportFormat is the kind of what the dataset of metadata was converted from,
// such as s3-inventory, and empty for one a listing made.
func ReportFormat(metadata reader.Metadata) string {
	if metadata.Origin == nil && metadata.SourceTime == nil && (metadata.Coverage == nil || metadata.Coverage.Consistency == nil) {
		return ""
	}
	if kind := metadata.OriginKind(); kind != "" {
		return kind
	}
	return reportUnnamed
}

// ReadTimes are when the listing of metadata began and ended, and for a
// converted report both the time it states. Each is nil when the manifest
// does not say.
func ReadTimes(metadata reader.Metadata) (started, finished *time.Time) {
	if ReportFormat(metadata) != "" {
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

// reportInventory is the inventory of a converted report. Swath proves no key
// absent by a report, since it can lack recent changes. Varve allows for those
// by the time it takes a report to be current through
// (storage.CurrentThrough), so here a report that holds everything its source
// gave answers as a listing that read everything does.
type reportInventory struct {
	Inventory
	at *time.Time
}

// openReport is inventory, or for a converted report that holds all of its
// source's rows its reportInventory.
func openReport(inventory Inventory, metadata reader.Metadata) Inventory {
	coverage := metadata.Coverage
	if ReportFormat(metadata) == "" || coverage == nil ||
		coverage.Complete == nil || !*coverage.Complete ||
		coverage.StopReason == nil || *coverage.StopReason != "end_of_scope" ||
		coverage.Unreadable == nil || *coverage.Unreadable != 0 ||
		coverage.Filters == nil || len(coverage.Filters) != 0 ||
		coverage.Exclusions == nil || len(coverage.Exclusions) != 0 {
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
