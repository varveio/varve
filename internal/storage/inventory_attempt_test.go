// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// staleResumeStore holds one inventory whose status a test changes, and
// answers it to every read.
type staleResumeStore struct {
	InventoryListStore
	mu     sync.Mutex
	record InventoryRecord
}

func (store *staleResumeStore) GetInventoryRecord(context.Context, extid.Payload) (InventoryRecord, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.record, nil
}

func (store *staleResumeStore) setStatus(status InventoryStatus) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.record.Status = status
}

// stalledRunner is the runner whose Reopen, where a resume takes the
// inventory's folder, runs stall first.
type stalledRunner struct {
	ListingRunner
	stall func()
}

func (runner stalledRunner) Reopen(extid.StorageID, extid.Payload) (ListingProcess, error) {
	runner.stall()
	return releasedProcess{}, nil
}

// releasedProcess is a held folder that gives itself up.
type releasedProcess struct {
	ListingProcess
}

func (releasedProcess) Release() error {
	return nil
}

// TestAResumeThatTakesTheFolderAfterTheDeadlineIsRefusedForTheStatusItFinds
// reads an interrupted inventory, then stalls where it takes the folder
// for longer than a resume waits for another; meanwhile another resume
// ran the inventory to completed. The stalled resume is refused for that
// status, not answered UNAVAILABLE.
func TestAResumeThatTakesTheFolderAfterTheDeadlineIsRefusedForTheStatusItFinds(t *testing.T) {
	attempt := int64(1)
	id := extid.Payload{1}
	store := &staleResumeStore{record: InventoryRecord{
		ID:        id,
		StorageID: extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}},
		Status:    InventoryInterrupted,
		Ownership: InventoryManaged,
		Attempt:   &attempt,
	}}

	clock := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	runner := stalledRunner{stall: func() {
		store.setStatus(InventoryCompleted)
		clock = clock.Add(2 * resumeContention)
	}}
	lister := NewInventoryLister(store, nil, nil, runner, OwnHome{}, false)
	lister.now = func() time.Time { return clock }
	defer func() { _ = lister.Close(context.Background()) }()

	_, err := lister.Resume(context.Background(), id)
	var refused *apierr.Error
	if !errors.As(err, &refused) || refused.Code() != apierr.CodeInventoryNotResumable || refused.Details()["reason"] != "status" || refused.Details()["status"] != "completed" {
		t.Fatalf("Resume = %v", err)
	}
}

// sampledRunner reports one progress sample.
type sampledRunner struct {
	ListingRunner
	sample InventoryProgress
}

func (runner sampledRunner) Progress(extid.StorageID, extid.Payload) *InventoryProgress {
	return &runner.sample
}

// WithProgress answers a listing's progress sample to the microsecond,
// and keeps one taken in the microsecond its attempt started, though an
// earlier release recorded the start with nanoseconds.
func TestWithProgressIsToTheMicrosecond(t *testing.T) {
	started := time.Date(2026, 12, 1, 10, 0, 0, 123456500, time.UTC)
	want := time.Date(2026, 12, 1, 10, 0, 0, 123456000, time.UTC)
	lister := &InventoryLister{runner: sampledRunner{sample: InventoryProgress{EntryCount: 3, UpdatedAt: started.Add(289)}}}

	record := lister.WithProgress(InventoryRecord{Status: InventoryRunning, Ownership: InventoryManaged, AttemptStartedAt: &started})
	if record.Progress == nil || record.Progress.EntryCount != 3 || !record.Progress.UpdatedAt.Equal(want) {
		t.Fatalf("progress = %+v, want 3 entries at %v", record.Progress, want)
	}
}
