// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"

	"github.com/varveio/varve/internal/extid"
)

// InventoryStageImporting marks a carried attempt reading its published listing.
const InventoryStageImporting InventoryStage = "importing"

// InventoryResumeReason describes how a new attempt would start for an
// interrupted inventory, given the current state of its workspace.
type InventoryResumeReason string

const (
	// InventoryResumeCheckpoint carries on from a checkpoint.
	InventoryResumeCheckpoint InventoryResumeReason = "checkpoint_available"
	// InventoryResumeNotStarted starts anew in an empty workspace.
	InventoryResumeNotStarted InventoryResumeReason = "not_started"
	// InventoryResumeAnew starts anew when there are unfinished files but no checkpoint.
	InventoryResumeAnew InventoryResumeReason = "restart_required"
	// InventoryResumeMissing refuses because the workspace is gone.
	InventoryResumeMissing InventoryResumeReason = "workspace_missing"
)

// InventoryProgressPhase is a known phase of the lister's progress.
type InventoryProgressPhase string

// The four reportable lister phases.
const (
	InventoryProgressListing    InventoryProgressPhase = "listing"
	InventoryProgressDraining   InventoryProgressPhase = "draining"
	InventoryProgressPublishing InventoryProgressPhase = "publishing"
	InventoryProgressFinished   InventoryProgressPhase = "finished"
)

// Valid reports whether phase is a reportable lister phase.
func (phase InventoryProgressPhase) Valid() bool {
	switch phase {
	case InventoryProgressListing, InventoryProgressDraining, InventoryProgressPublishing, InventoryProgressFinished:
		return true
	}
	return false
}

// WithDetails answers record with the workspace facts that its status
// admits, and with what its settlement deleted. These facts can change after
// the row was read.
func (lister *InventoryLister) WithDetails(ctx context.Context, record InventoryRecord) InventoryRecord {
	if record.Status == InventoryCompleted && record.Deleted == nil {
		record.Deleted = lister.deletions.of(ctx, record.ID)
		if record.Deleted == nil && record.Ownership == InventoryExternal {
			record.Deleted = []extid.Payload{} // Recording a listing kept in place deletes none.
		}
	}
	if record.Status == InventoryCompleted {
		record.Analysis = lister.analysisOf(record)
	}
	if record.Ownership != InventoryManaged {
		if !record.Status.Active() {
			_ = lister.deletions.of(ctx, record.ID) // Once its commit holds nothing any more.
		}
		return lister.WithProgress(record)
	}

	if record.Status.Listing() && record.Attempt != nil && lister.importingAttempt(record.ID, *record.Attempt) {
		record.Stage = InventoryStageImporting
	}

	if lister.runner != nil {
		switch {
		case record.Status.Active():
			record.Supervised = lister.runner.InventorySupervised(ctx, record.StorageID, record.ID)
		case record.Status == InventoryInterrupted && !record.IsReport():
			record.ResumeReason = lister.runner.InventoryResumeReason(record.StorageID, record.ID)
		}

		if record.Status == InventoryCompleted && record.Result != nil {
			record.StoredBytes = lister.runner.InventoryStoredBytes(ctx, record.StorageID, record.ID, record.Result.ManifestSHA256)
		}
	}
	return lister.WithProgress(record)
}

func (lister *InventoryLister) importingAttempt(id extid.Payload, attempt int64) bool {
	carried := &lister.carried
	carried.mu.Lock()
	defer carried.mu.Unlock()
	listing := carried.running[carriedWork{inventory: id}]
	return attempt > 0 && listing != nil && listing.importing == attempt
}

// WithProgress answers record with the current attempt's latest sample,
// its time an Instant. That of a commit is of what this process has read of its
// listing, and none of one that another process carries.
func (lister *InventoryLister) WithProgress(record InventoryRecord) InventoryRecord {
	if !record.Status.Listing() || record.AttemptStartedAt == nil {
		return record
	}
	if record.Ownership != InventoryManaged {
		record.Progress = lister.readProgress(carriedWork{inventory: record.ID})
		return record
	}
	if lister.runner == nil {
		return record
	}
	progress := lister.runner.Progress(record.StorageID, record.ID)
	if progress == nil {
		return record
	}
	// Both cut: an attempt an earlier release started keeps its
	// nanoseconds, and a sample taken in its microsecond is the attempt's.
	sample := *progress
	sample.UpdatedAt = Instant(sample.UpdatedAt)
	if !sample.UpdatedAt.Before(Instant(*record.AttemptStartedAt)) {
		record.Progress = &sample
	}
	return record
}
