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

// listingDetailReader reads current workspace facts when the runner has a
// local inventory workspace.
type listingDetailReader interface {
	InventorySupervised(context.Context, extid.StorageID, extid.Payload) *bool
	InventoryResumeReason(extid.StorageID, extid.Payload) InventoryResumeReason
}

// WithDetails answers record with the workspace facts that its status
// admits. These facts can change after the row was read.
func (lister *InventoryLister) WithDetails(ctx context.Context, record InventoryRecord) InventoryRecord {
	if record.Ownership != InventoryManaged {
		return record
	}

	if record.Status.Listing() && record.Attempt != nil && lister.importingAttempt(record.ID, *record.Attempt) {
		record.Stage = InventoryStageImporting
	}

	if details, ok := lister.runner.(listingDetailReader); ok {
		switch {
		case record.Status.Active():
			record.Supervised = details.InventorySupervised(ctx, record.StorageID, record.ID)
		case record.Status == InventoryInterrupted:
			record.ResumeReason = details.InventoryResumeReason(record.StorageID, record.ID)
		}
	}

	if record.Status == InventoryCompleted && record.Result != nil {
		if reader, ok := lister.runner.(interface {
			InventoryStoredBytes(context.Context, extid.StorageID, extid.Payload, string) *int64
		}); ok {
			record.StoredBytes = reader.InventoryStoredBytes(ctx, record.StorageID, record.ID, record.Result.ManifestSHA256)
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
	if !record.Status.Listing() || record.Ownership != InventoryManaged || record.AttemptStartedAt == nil {
		return record
	}
	readProgress := lister.runner.Progress
	if details, ok := lister.runner.(interface {
		DetailedInventoryProgress(extid.StorageID, extid.Payload) *InventoryProgress
	}); ok {
		readProgress = details.DetailedInventoryProgress
	}
	progress := readProgress(record.StorageID, record.ID)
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
