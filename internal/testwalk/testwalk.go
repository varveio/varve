// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package testwalk is a swath walk over entries held in memory that does
// what the walk contract permits and no more (listing.WalkBatch), so that a
// test of a caller fails when the caller depends on more than the contract
// promises. Only tests import it.
package testwalk

import (
	"bytes"
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/varveio/swath/reader/listing"
)

// concurrent reports whether request lets a walk call emit from several
// goroutines at once. In swath v0.5.0 a backend calls emit "from one
// goroutine, one batch at a time, in no order", whatever the request. Once
// the dependency has listing.WalkRequest.ConcurrentEmit, this returns
// request.ConcurrentEmit && request.Workers != 1, as an inventory's walk
// does, and Concurrent sets that flag.
func concurrent(listing.WalkRequest) bool { return false }

// Concurrent is request with concurrent emits permitted, where the contract
// can say so (concurrent). A test of a wrapper's Walk asks through it, so
// that the test drives the wrapper's emit from several goroutines as soon
// as the contract allows it.
func Concurrent(request listing.WalkRequest) listing.WalkRequest { return request }

// maxBatches bounds the batches of one walk, and so its goroutines.
const maxBatches = 64

// Listing is a listing in memory. Its Walk hands emit each of Entries at or
// under the request's prefix once, and each of Unread once, in batches of a
// few entries, in an order shuffled with a fixed seed whatever the request,
// and each Unread in a batch of its own among them, as a live walk hands
// on a place as it meets it. A batch and every key and value it reaches
// are copies valid only until emit returns; then they are overwritten, so a
// caller that keeps one reads garbage. The keys of a batch share one buffer:
// appending to one overwrites the next.
//
// Where the request permits concurrent emits (Concurrent), every batch is
// handed over on a goroutine of its own, all released at once, so that the
// race detector sees any two calls of emit as concurrent; otherwise emit is
// called from the goroutine that called Walk.
//
// The walk stops at the first error emit returns, which Walk returns
// unchanged, or when ctx ends. Nothing is handed over after either, nor
// after Walk returns.
type Listing struct {
	Entries []listing.Entry
	Unread  []listing.Unread
	// Evidence is the walk's. A walk that finishes having handed on no
	// Unread is Complete when Evidence.Unlocated is 0.
	Evidence listing.Evidence
	// StopAfter, when above zero, ends the walk after that many batches:
	// with Err, or, when Err is nil, once ctx ends, as a walk a listing
	// budget cuts short.
	StopAfter int
	Err       error
}

// Walk walks the listing as Listing says.
func (l Listing) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	parts := l.batches(request.Prefix)
	if l.StopAfter > 0 {
		parts = parts[:min(l.StopAfter, len(parts))]
	}

	w := walk{emit: emit}
	if concurrent(request) {
		start := make(chan struct{})
		var ready, done sync.WaitGroup
		ready.Add(len(parts))
		for _, part := range parts {
			done.Go(func() {
				ready.Done()
				<-start
				w.hand(ctx, part)
			})
		}
		ready.Wait()
		close(start)
		done.Wait()
	} else {
		for _, part := range parts {
			if !w.hand(ctx, part) {
				break
			}
		}
	}

	summary := listing.WalkSummary{Entries: w.entries.Load(), Unread: w.unread.Load(), Evidence: l.Evidence}
	err := w.err
	switch {
	case err != nil:
	case ctx.Err() != nil:
		err = ctx.Err()
	case l.StopAfter > 0 && l.Err != nil:
		err = l.Err
	case l.StopAfter > 0:
		<-ctx.Done()
		err = ctx.Err()
	default:
		unlocated := l.Evidence.Unlocated
		summary.Complete = summary.Unread == 0 && unlocated != nil && *unlocated == 0
	}
	return summary, err
}

// batches is what a walk of prefix hands over: the entries under it in
// key order, shuffled and cut into batches of one to three, more for a
// large listing, and a batch for each Unread, shuffled among them.
func (l Listing) batches(prefix []byte) []listing.WalkBatch {
	var entries []listing.Entry
	for _, entry := range l.Entries {
		if bytes.HasPrefix(entry.Key, prefix) {
			entries = append(entries, entry)
		}
	}
	slices.SortStableFunc(entries, func(a, b listing.Entry) int { return bytes.Compare(a.Key, b.Key) })
	random := rand.New(rand.NewPCG(1, 2))
	random.Shuffle(len(entries), func(i, j int) { entries[i], entries[j] = entries[j], entries[i] })

	var batches []listing.WalkBatch
	least := (len(entries) + maxBatches - 1) / maxBatches
	for len(entries) > 0 {
		n := min(len(entries), max(least, 1+random.IntN(3)))
		batches = append(batches, listing.WalkBatch{Entries: entries[:n:n]})
		entries = entries[n:]
	}
	for _, place := range l.Unread {
		batches = append(batches, listing.WalkBatch{Unread: []listing.Unread{place}})
	}
	random.Shuffle(len(batches), func(i, j int) { batches[i], batches[j] = batches[j], batches[i] })
	return batches
}

// walk is one Walk: what it handed over and the first error emit returned,
// which Walk reads once every call of emit has returned.
type walk struct {
	emit            func(listing.WalkBatch) error
	entries, unread atomic.Int64
	stopped         atomic.Bool
	once            sync.Once
	err             error
}

// hand lends emit a copy of batch unless the walk has stopped, and
// overwrites the copy once emit returns. It reports whether to go on.
func (w *walk) hand(ctx context.Context, batch listing.WalkBatch) bool {
	if w.stopped.Load() || ctx.Err() != nil {
		return false
	}
	lent := lend(batch)
	w.entries.Add(int64(len(batch.Entries)))
	w.unread.Add(int64(len(batch.Unread)))
	err := w.emit(lent.batch)
	lent.poison()
	if err != nil {
		w.once.Do(func() { w.err = err })
		w.stopped.Store(true)
	}
	return err == nil
}

// lent is a batch copied for one call of emit, and the memory it reaches.
type lent struct {
	batch   listing.WalkBatch
	keys    []byte
	ints    []int64
	words   []uint64
	links   []uint32
	times   []time.Time
	classes []string
}

// errLent is the reason of an Unread read after its emit returned.
var errLent = errors.New("testwalk: read after emit returned")

func lend(batch listing.WalkBatch) *lent {
	n, size := len(batch.Entries), 0
	for _, entry := range batch.Entries {
		size += len(entry.Key) + len(entry.LinkTarget)
	}
	for _, place := range batch.Unread {
		size += len(place.Key)
	}
	l := &lent{
		keys:  make([]byte, 0, size),
		ints:  make([]int64, 0, 2*n),
		words: make([]uint64, 0, 2*n),
		links: make([]uint32, 0, n), times: make([]time.Time, 0, n), classes: make([]string, 0, n),
	}
	l.batch.Entries = make([]listing.Entry, n)
	for i, entry := range batch.Entries {
		entry.Key, entry.LinkTarget = l.key(entry.Key), l.key(entry.LinkTarget)
		entry.Size, entry.AllocatedBytes = value(&l.ints, entry.Size), value(&l.ints, entry.AllocatedBytes)
		entry.Device, entry.Inode = value(&l.words, entry.Device), value(&l.words, entry.Inode)
		entry.Links, entry.LastModified = value(&l.links, entry.Links), value(&l.times, entry.LastModified)
		entry.StorageClass = value(&l.classes, entry.StorageClass)
		l.batch.Entries[i] = entry
	}
	for _, place := range batch.Unread {
		l.batch.Unread = append(l.batch.Unread, listing.Unread{Key: l.key(place.Key), Reason: place.Reason})
	}
	return l
}

// key copies key into the batch's buffer, which has room for it, and
// returns the copy, whose capacity runs on over the keys after it.
func (l *lent) key(key []byte) []byte {
	if key == nil {
		return nil
	}
	start := len(l.keys)
	l.keys = append(l.keys, key...)
	return l.keys[start:len(l.keys):cap(l.keys)]
}

// value copies *v into store, which has room for it, and points to the copy.
func value[T any](store *[]T, v *T) *T {
	if v == nil {
		return nil
	}
	*store = append(*store, *v)
	return &(*store)[len(*store)-1]
}

// poison overwrites everything the batch lent.
func (l *lent) poison() {
	fill(l.keys, 0xff)
	fill(l.ints, math.MinInt64/2)
	fill(l.words, math.MaxUint64)
	fill(l.links, math.MaxUint32)
	fill(l.times, time.Unix(math.MaxInt32, 0))
	fill(l.classes, "LENT")
	for i := range l.batch.Entries {
		l.batch.Entries[i].Kind = 0
	}
	for i := range l.batch.Unread {
		l.batch.Unread[i].Reason = errLent
	}
}

func fill[T any](values []T, v T) {
	for i := range values {
		values[i] = v
	}
}
