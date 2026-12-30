// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// AnalysisState is an analysis of an inventory in use as the process that makes
// it knows it, in memory alone: the record keeps the totals that a completed one
// stored, and nothing of how it ended. Of the statuses it never has
// InventoryPending.
type AnalysisState struct {
	ID        extid.Payload
	Status    InventoryStatus
	StartedAt time.Time

	// Progress is how much of the listing has been read, nil before the first of
	// it and once the analysis has ended.
	Progress *InventoryProgress

	// Result is what a completed one stored, and Err why a failed one stored
	// nothing.
	Result *InventoryAnalysis
	Err    error

	inventory extid.Payload
	options   FiguresOptions
	endedAt   time.Time
}

// How long, and how many of each storage, the analyses that have ended are kept
// once another of the storage has started, for the clients that still follow
// them (api/v1/spec/api/analyzeInventory.md#how-long-it-is-kept).
const (
	analysisKeptFor  = 10 * time.Minute
	analysesKeptMost = 16
)

// inventoryAnalyses are the analyses that this process made or makes, those of
// each storage in the order they started. Only the last can be active.
type inventoryAnalyses struct {
	mu   sync.Mutex
	kept map[extid.StorageID][]*AnalysisState
}

// last is the last analysis of the storage id, nil for none. The caller holds mu.
func (analyses *inventoryAnalyses) last(id extid.StorageID) *AnalysisState {
	kept := analyses.kept[id]
	if len(kept) == 0 {
		return nil
	}
	return kept[len(kept)-1]
}

// start makes state the last analysis of the storage id, and forgets those that
// have been kept long enough. The caller holds mu.
func (analyses *inventoryAnalyses) start(id extid.StorageID, state *AnalysisState) {
	kept := slices.DeleteFunc(analyses.kept[id], func(ended *AnalysisState) bool {
		return state.StartedAt.Sub(ended.endedAt) > analysisKeptFor
	})
	kept = slices.Delete(kept, 0, max(0, len(kept)-analysesKeptMost))
	if analyses.kept == nil {
		analyses.kept = map[extid.StorageID][]*AnalysisState{}
	}
	analyses.kept[id] = append(kept, state)
}

// Analyzing makes lister carry the analyses of service (Analyze), and returns
// it.
func (lister *InventoryLister) Analyzing(service *Service) *InventoryLister {
	lister.analyzer = service
	return lister
}

// Analyze starts an analysis of the inventory that the storage id has in use
// (Service.AnalyzeInventory) and answers that inventory and true. The analysis
// goes on after Analyze returns, until it ends, is canceled or Close stops it.
// One with the same options that is on its way is answered with false, and any
// other of the storage refuses this one (AnalysisInProgress). The checks that
// read no listing are made first, and refuse.
func (lister *InventoryLister) Analyze(ctx context.Context, id extid.StorageID, options FiguresOptions) (InventoryChange, error) {
	if lister.analyzer == nil {
		return InventoryChange{}, apierr.New(apierr.CodeUnavailable, "stored totals cannot be built by this server", nil)
	}
	plan, err := lister.analyzer.planAnalysis(ctx, id, options)
	if err != nil {
		return InventoryChange{}, err
	}
	record, err := lister.store.GetInventoryRecord(ctx, plan.inventory())
	if err != nil {
		return InventoryChange{}, err
	}
	started, err := lister.startAnalysis(plan, &record)
	return InventoryChange{Inventory: record, Changed: started}, err
}

// startAnalysis starts the analysis of plan, and reports false when it is on its
// way already. Either is then the analysis of record.
func (lister *InventoryLister) startAnalysis(plan analysisPlan, record *InventoryRecord) (bool, error) {
	startedAt := Instant(lister.now())
	id, err := extid.NewPayload(startedAt, lister.random)
	if err != nil {
		return false, err
	}

	analyses := &lister.analyses
	analyses.mu.Lock()
	defer analyses.mu.Unlock()
	if last := analyses.last(plan.storage); last != nil && last.Status.Active() {
		if last.inventory == plan.inventory() && last.options == plan.options {
			record.Analysis = lister.shownAnalysis(last)
			return false, nil
		}
		return false, analysisInProgress(plan.storage, last.inventory)
	}

	ctx, err := lister.carry(carriedWork{plan.inventory(), true})
	if err != nil {
		return false, err
	}
	state := &AnalysisState{ID: id, Status: InventoryRunning, StartedAt: startedAt, inventory: plan.inventory(), options: plan.options}
	analyses.start(plan.storage, state)
	record.Analysis = lister.shownAnalysis(state)
	go lister.runAnalysis(ctx, plan, state)
	return true, nil
}

// runAnalysis makes the analysis of plan and writes how it ended to state.
func (lister *InventoryLister) runAnalysis(ctx context.Context, plan analysisPlan, state *AnalysisState) {
	result, err := guarded(func() (InventoryAnalysis, error) { return lister.analyzer.analyze(ctx, plan) })
	stopped := ctx.Err() != nil

	analyses := &lister.analyses
	analyses.mu.Lock()
	defer analyses.mu.Unlock()
	state.endedAt = Instant(lister.now())
	switch {
	case err == nil:
		// What it stored stays, also when a cancel came too late to stop it.
		state.Status, state.Result = InventoryCompleted, &result
	case state.Status == InventoryCanceling:
		state.Status = InventoryCanceled
	case stopped:
		state.Status = InventoryInterrupted
	default:
		state.Status, state.Err = InventoryFailed, err
		if writeUncertain(err) { // It is the server's failure, and says less on the wire.
			lister.logError(ctx, "an analysis failed", InventoryRecord{ID: plan.inventory(), StorageID: plan.storage}, err)
		}
	}
	// Another can start as soon as this one reads as ended.
	lister.drop(carriedWork{plan.inventory(), true})
}

// ShowAnalysis is record with its analysis id in place of the last one, as it is
// now, while this process keeps it, and record as it is once it does not.
func (lister *InventoryLister) ShowAnalysis(record InventoryRecord, id extid.Payload) InventoryRecord {
	analyses := &lister.analyses
	analyses.mu.Lock()
	defer analyses.mu.Unlock()
	for _, state := range analyses.kept[record.StorageID] {
		if state.ID == id && state.inventory == record.ID {
			record.Analysis = lister.shownAnalysis(state)
		}
	}
	return record
}

// lastAnalysisOf is the last analysis of the storage of record, as it is now,
// when it is of record, and nil otherwise.
func (lister *InventoryLister) lastAnalysisOf(record InventoryRecord) *AnalysisState {
	analyses := &lister.analyses
	analyses.mu.Lock()
	defer analyses.mu.Unlock()
	last := analyses.last(record.StorageID)
	if last == nil || last.inventory != record.ID {
		return nil
	}
	return lister.shownAnalysis(last)
}

// shownAnalysis is a copy of state, with the progress of an active one. The
// caller holds the lock of the analyses.
func (lister *InventoryLister) shownAnalysis(state *AnalysisState) *AnalysisState {
	shown := *state
	if shown.Status.Active() {
		shown.Progress = lister.readProgress(carriedWork{state.inventory, true})
	}
	return &shown
}

// cancelAnalysis asks the analysis of record that is running to stop, and
// reports whether there is one. It can still complete.
func (lister *InventoryLister) cancelAnalysis(record InventoryRecord) bool {
	analyses := &lister.analyses
	analyses.mu.Lock()
	defer analyses.mu.Unlock()
	last := analyses.last(record.StorageID)
	if last == nil || last.inventory != record.ID || last.Status != InventoryRunning {
		return false
	}
	last.Status = InventoryCanceling
	lister.stopCarried(carriedWork{record.ID, true})
	return true
}

// analysisInProgress refuses an analysis of the storage id while the one of
// inventory is on its way with other options, or for an inventory that was in
// use before.
func analysisInProgress(id extid.StorageID, inventory extid.Payload) error {
	named := extid.NewInventoryID(inventory).String()
	message := fmt.Sprintf("%s already has an analysis in progress (of %s); wait for it to finish or cancel it first", id, named)
	return apierr.New(apierr.CodeInventoryInProgress, message, map[string]any{
		"storage_id":   id.String(),
		"inventory_id": named,
	})
}

// guarded is what work returns, or an error in place of its panic: it reads a
// listing that someone else wrote, on a goroutine with no request whose handler
// would catch one.
func guarded[T any](work func() (T, error)) (result T, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = apierr.Wrap(apierr.CodeInternal, "internal error", nil, errors.Join(fmt.Errorf("panic: %v", recovered), errors.New(string(debug.Stack()))))
		}
	}()
	return work()
}
