// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// carriedListings are the listings this process carries, each with what
// asks its lister to stop, and the lifetime that ends them all.
type carriedListings struct {
	mu       sync.Mutex
	running  map[carriedWork]*carriedListing
	lifetime context.Context
	stop     context.CancelFunc
	closed   bool
	done     sync.WaitGroup
}

// carriedWork names what a process carries: the listing or the commit of an
// inventory, which its status shows, or an analysis of it, which can start
// while the last of the other is still being given up.
type carriedWork struct {
	inventory extid.Payload
	analysis  bool
}

// carriedListing holds the stop signal and the attempt currently reading
// a published listing, with zero while outside that read.
type carriedListing struct {
	stop      context.CancelFunc
	importing int64

	// read counts the entries read under the listing's context (CountEntries).
	read *readEntries
}

// carry counts one more listing this process carries and returns the
// context whose end asks its lister to stop: errStopping once Close has
// begun, errCarried for a listing it carries already.
func (lister *InventoryLister) carry(id carriedWork) (context.Context, error) {
	carried := &lister.carried
	carried.mu.Lock()
	defer carried.mu.Unlock()
	switch {
	case carried.closed:
		return nil, errStopping
	case carried.running[id] != nil:
		return nil, errCarried
	}

	ctx, stop := context.WithCancel(carried.lifetime)
	read := &readEntries{now: lister.now}
	carried.running[id] = &carriedListing{stop: stop, read: read}
	carried.done.Add(1)
	return context.WithValue(ctx, readEntriesKey{}, read), nil
}

// readEntries counts the entries of a listing as they are read.
type readEntries struct {
	now func() time.Time

	mu      sync.Mutex
	entries int64
	bytes   int64
	at      time.Time
}

type readEntriesKey struct{}

// CountEntries counts entries more read of a listing, whose files and objects
// are bytes long together, for the progress of the commit or analysis whose
// context ctx is. Under any other context it does nothing. An entry read twice
// counts twice.
func CountEntries(ctx context.Context, entries int, bytes int64) {
	read, _ := ctx.Value(readEntriesKey{}).(*readEntries)
	if read == nil {
		return
	}
	at := Instant(read.now())
	read.mu.Lock()
	defer read.mu.Unlock()
	read.entries += int64(entries)
	read.bytes += bytes
	read.at = at
}

// readProgress is how much this process has read for the work id, nil when it
// does not carry it or has read nothing yet.
func (lister *InventoryLister) readProgress(id carriedWork) *InventoryProgress {
	carried := &lister.carried
	carried.mu.Lock()
	listing := carried.running[id]
	carried.mu.Unlock()
	if listing == nil {
		return nil
	}
	read := listing.read
	read.mu.Lock()
	defer read.mu.Unlock()
	if read.at.IsZero() {
		return nil
	}
	bytes := read.bytes
	return &InventoryProgress{EntryCount: read.entries, SizeBytes: &bytes, UpdatedAt: read.at}
}

// drop ends what carry counted.
func (lister *InventoryLister) drop(id carriedWork) {
	carried := &lister.carried
	carried.mu.Lock()
	listing := carried.running[id]
	delete(carried.running, id)
	carried.mu.Unlock()
	listing.stop()
	carried.done.Done()
}

func (lister *InventoryLister) carries(id carriedWork) bool {
	carried := &lister.carried
	carried.mu.Lock()
	defer carried.mu.Unlock()
	return carried.running[id] != nil
}

// stopCarried asks the lister of the listing id to stop, when this
// process carries it.
func (lister *InventoryLister) stopCarried(id carriedWork) {
	carried := &lister.carried
	carried.mu.Lock()
	listing := carried.running[id]
	carried.mu.Unlock()
	if listing != nil {
		listing.stop()
	}
}

// run marks the pending attempt starting and then running before the
// lister reads anything. Ending ctx or requesting a cancel asks the
// listing to stop. The attempt is settled before its ownership is released.
func (lister *InventoryLister) run(ctx context.Context, process ListingProcess, record InventoryRecord, target ListingTarget) {
	defer lister.drop(carriedWork{inventory: record.ID})
	record.Attempt = attemptOrFirst(record.Attempt)

	// The record's writes outlive the stop of the listing: an attempt
	// that Close or a cancel stops is still settled.
	write := context.WithoutCancel(ctx)
	notStarted := lister.runStartingAttempt(ctx, write, process, record, target)

	// A settlement that fails leaves the row active; once Release has
	// freed the lock, the next reader settles it (SettleStopped), as a
	// listing that was interrupted.
	_ = lister.settleAttempt(write, record, process, notStarted, SettledByWrite)
	lister.setImportingAttempt(record.ID, 0)
	_ = process.Release()
}

// runStartingAttempt reports whether the runner was unable to start.
func (lister *InventoryLister) runStartingAttempt(ctx, write context.Context, process ListingProcess, record InventoryRecord, target ListingTarget) bool {
	attempt := *record.Attempt
	if starting, err := lister.store.MarkInventoryStarting(write, record.ID, attempt); err != nil || !starting {
		return false
	}
	if started, err := lister.store.StartInventoryAttempt(write, record.ID, attempt, Instant(lister.now())); err != nil || !started {
		return false
	}

	go lister.watchCancel(ctx, record.ID, func(ctx context.Context) bool {
		state, err := lister.store.ListingAttemptState(ctx, record.ID, attempt)
		return err == nil && state.CancelRequested
	})
	return errors.Is(process.Run(ctx, target, attempt), ErrListerNotStarted)
}

func attemptOrFirst(attempt *int64) *int64 {
	if attempt != nil {
		return attempt
	}
	first := int64(1)
	return &first
}

func (lister *InventoryLister) setImportingAttempt(id extid.Payload, attempt int64) {
	carried := &lister.carried
	carried.mu.Lock()
	defer carried.mu.Unlock()
	if listing := carried.running[carriedWork{inventory: id}]; listing != nil {
		listing.importing = attempt
	}
}

// Close stops every listing this process carries and returns once each
// has been settled, or once ctx ends; it starts none after. A listing
// still carried when ctx ends is named in the error and left to the next
// reader: its settlement, should it come, is the only write it makes, and
// it is never written while its lister may still write (Run has not
// returned). Once this process has ended, what showed that it carried the
// listing goes with it, and with the lister when that is the last to hold
// it, and the next reader settles the listing (SettleStopped).
func (lister *InventoryLister) Close(ctx context.Context) error {
	carried := &lister.carried
	carried.mu.Lock()
	carried.closed = true
	carried.mu.Unlock()
	carried.stop()

	settled := make(chan struct{})
	go func() {
		carried.done.Wait()
		close(settled)
	}()
	select {
	case <-settled:
		return nil
	case <-ctx.Done():
	}
	return fmt.Errorf("listings still stopping when the lister closed, left for the next reader to settle: %s: %w", strings.Join(lister.carriedIDs(), ", "), ctx.Err())
}

// carriedIDs are the inventory IDs of the listings this process carries,
// in order.
func (lister *InventoryLister) carriedIDs() []string {
	carried := &lister.carried
	carried.mu.Lock()
	defer carried.mu.Unlock()

	ids := make([]string, 0, len(carried.running))
	for work := range carried.running {
		ids = append(ids, extid.NewInventoryID(work.inventory).String())
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}
