// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"unsafe"
)

// batchPool counts the batches a scan hands over on one goroutine per
// tally, as serial counting would assign them: the nth batch handed over
// goes to tally n mod tallies, and each tally counts its batches in the
// order they were handed over: what a tally's limits drop depends on that
// order alone, not on the counting goroutines' schedule. Batches handed
// over from several goroutines at once have no order, and may reach a
// tally in either order of their numbers. A scanner lends each
// batch only until its callback returns, so deliver copies it into one of
// a bounded set of owned batches; once every owned batch is taken, deliver
// waits, which is the walk's backpressure. deliver is safe for concurrent
// use: a walk that hands batches over from several goroutines copies them
// on those goroutines at once.
//
// The first failure, of a count, of the walk or the caller's cancellation,
// is the pool's cause. It cancels the walk, the batches not yet counted are
// dropped, and wait returns it.
type batchPool struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	count  func(tally int, batch Batch) error

	free      chan *ownedBatch
	tallies   []chan *ownedBatch
	delivered atomic.Int64
	done      sync.WaitGroup

	mountMu sync.Mutex
	mount   int
}

// ownedBatches keeps owned batches, grown to a listing's batch size, from
// one scan to the next, so a report does not allocate them again.
var ownedBatches = sync.Pool{New: func() any { return &ownedBatch{} }}

// ownedKeep is the most a reused owned batch keeps of its storage. 1 MiB
// holds a listing's batch of 1024 entries, its rows and its keys, unless
// the keys average several hundred bytes, and bounds what the 4 owned
// batches of each tally keep to 4 MiB. A larger one, from an unusually
// large batch or long keys, is left to the collector.
const ownedKeep = 1 << 20

// startPool starts a batchPool; a test wraps the counts to hold them.
var startPool = startBatchPool

// startBatchPool starts one goroutine per tally calling count. Scan under
// the returned pool's ctx, handing batches to deliver, and finish with wait.
func startBatchPool(ctx context.Context, tallies int, count func(tally int, batch Batch) error) *batchPool {
	ctx, cancel := context.WithCancelCause(ctx)
	// Up to tallies readers copy at once while the tallies count, so twice
	// that leaves a queued batch for each tally, and the readers do not wait
	// for the slowest count.
	batches := 4 * tallies
	pool := &batchPool{
		ctx:     ctx,
		cancel:  cancel,
		count:   count,
		free:    make(chan *ownedBatch, batches),
		tallies: make([]chan *ownedBatch, tallies),
	}
	for range batches {
		pool.free <- ownedBatches.Get().(*ownedBatch)
	}
	for tally := range pool.tallies {
		pool.tallies[tally] = make(chan *ownedBatch, batches)
		pool.done.Go(func() { pool.countInto(tally) })
	}

	return pool
}

func (pool *batchPool) countInto(tally int) {
	for owned := range pool.tallies[tally] {
		if pool.ctx.Err() == nil {
			if err := pool.count(tally, owned); err != nil {
				pool.cancel(err)
			}
		}
		pool.free <- owned
	}
}

// deliver copies batch, which is valid only until it returns, and queues
// the copy for its tally. Once the pool is canceled it queues nothing and
// returns the cause.
func (pool *batchPool) deliver(batch Batch) error {
	if mounted, ok := batch.(mountedBatch); ok {
		pool.mountMu.Lock()
		if pool.mount != mounted.listing {
			if pool.mount != 0 {
				pool.drainMount()
			}
			pool.mount = mounted.listing
		}
		pool.mountMu.Unlock()
	}

	var owned *ownedBatch
	select {
	case owned = <-pool.free:
	case <-pool.ctx.Done():
		return context.Cause(pool.ctx)
	}

	// Cancellation can come with a free batch ready, or during the copy.
	if pool.ctx.Err() == nil {
		owned.fill(batch)
	}
	if pool.ctx.Err() != nil {
		pool.free <- owned
		return context.Cause(pool.ctx)
	}
	tally := (pool.delivered.Add(1) - 1) % int64(len(pool.tallies))
	pool.tallies[tally] <- owned
	return nil
}

// drainMount takes every buffer before returning any, so all earlier counts
// have finished before the new mount can claim linked identities. Mounts are
// scanned sequentially, and mountMu excludes other deliveries of the new mount.
func (pool *batchPool) drainMount() {
	buffers := make([]*ownedBatch, cap(pool.free))
	for index := range buffers {
		buffers[index] = <-pool.free
	}
	for _, owned := range buffers {
		pool.free <- owned
	}
}

// wait records walked, the scan's own result, unless a failure came first,
// waits until every queued batch is counted or dropped, and returns the
// first failure. A rescan request drains the counts without canceling them.
func (pool *batchPool) wait(walked error) error {
	if walked != nil && !errors.Is(walked, errRescan) {
		pool.cancel(walked)
	}
	for _, queue := range pool.tallies {
		close(queue)
	}
	pool.done.Wait()
	// The walk has returned and every count has finished, so each owned
	// batch is back.
	for range cap(pool.free) {
		owned := <-pool.free
		if cap(owned.bytes)+cap(owned.rows)*int(unsafe.Sizeof(ownedRow{})) <= ownedKeep {
			ownedBatches.Put(owned)
		}
	}

	err := context.Cause(pool.ctx)
	pool.cancel(nil)
	if err != nil {
		return err
	}
	return walked
}

// ownedBatch is a Batch copied out of a borrowed one, every value and folder
// issue as the borrowed batch reported it.
type ownedBatch struct {
	bytes []byte
	rows  []ownedRow
}

type ownedRow struct {
	key, class, kind span
	classed, entry   bool
	size             int64
	modified         int64
	dated            bool
	identity         Identity
	issue            FolderIssue
}

// span is where a borrowed value's copy lies in ownedBatch.bytes.
type span struct{ start, end int }

// fill replaces owned's rows with batch's.
func (owned *ownedBatch) fill(batch Batch) {
	issues, _ := batch.(interface{ folderIssue(int) FolderIssue })
	owned.bytes, owned.rows = owned.bytes[:0], owned.rows[:0]
	for index := range batch.Len() {
		row := ownedRow{key: owned.keep(batch.Key(index)), size: batch.Size(index), identity: batch.Identity(index)}
		row.modified, row.dated = batch.LastModified(index)
		class, classed := batch.StorageClass(index)
		row.class, row.classed = owned.keep(class), classed
		kind, entry := batch.Kind(index)
		row.kind, row.entry = owned.keep(kind), entry
		if issues != nil {
			row.issue = issues.folderIssue(index)
		}
		owned.rows = append(owned.rows, row)
	}
}

func (owned *ownedBatch) keep(value []byte) span {
	start := len(owned.bytes)
	owned.bytes = append(owned.bytes, value...)
	return span{start, len(owned.bytes)}
}

func (owned *ownedBatch) bytesAt(at span) []byte { return owned.bytes[at.start:at.end:at.end] }

func (owned *ownedBatch) Len() int { return len(owned.rows) }

func (owned *ownedBatch) Key(i int) []byte { return owned.bytesAt(owned.rows[i].key) }

func (owned *ownedBatch) Size(i int) int64 { return owned.rows[i].size }

func (owned *ownedBatch) LastModified(i int) (int64, bool) {
	return owned.rows[i].modified, owned.rows[i].dated
}

func (owned *ownedBatch) StorageClass(i int) ([]byte, bool) {
	if !owned.rows[i].classed {
		return nil, false
	}
	return owned.bytesAt(owned.rows[i].class), true
}

func (owned *ownedBatch) Kind(i int) ([]byte, bool) {
	if !owned.rows[i].entry {
		return nil, false
	}
	return owned.bytesAt(owned.rows[i].kind), true
}

func (owned *ownedBatch) Identity(i int) Identity { return owned.rows[i].identity }

func (owned *ownedBatch) folderIssue(i int) FolderIssue { return owned.rows[i].issue }
