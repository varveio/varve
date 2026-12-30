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

// Deletions is what this lister's process remembers of the inventories it
// deleted. The receiver of the same process shares it (NewInventoryReceiver).
func (lister *InventoryLister) Deletions() *InventoryDeletions {
	return lister.deletions
}

// WithDetails answers record with the workspace facts that its status
// admits, and with what its settlement deleted. These facts can change after
// the row was read.
func (lister *InventoryLister) WithDetails(ctx context.Context, record InventoryRecord) InventoryRecord {
	switch {
	case record.Ownership == InventoryExternal:
		record.Deleted = []extid.Payload{} // Recording a listing kept in place deletes none.
	case record.Status == InventoryCompleted && record.Deleted == nil:
		record.Deleted = lister.deletions.of(ctx, record.ID)
	}
	if record.Ownership != InventoryManaged {
		return record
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
	listing := carried.running[id]
	return attempt > 0 && listing != nil && listing.importing == attempt
}

// WithProgress answers record with the current attempt's latest sample,
// its time an Instant.
func (lister *InventoryLister) WithProgress(record InventoryRecord) InventoryRecord {
	if !record.Status.Listing() || record.Ownership != InventoryManaged || record.AttemptStartedAt == nil || lister.runner == nil {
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
