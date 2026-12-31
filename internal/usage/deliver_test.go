// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/swath/reader/listing"
)

// lendingWalker hands its entries to emit from one goroutine, a few at a
// time, as swath's walk does, lending every key and value from buffers it
// overwrites once emit returns: a count that keeps a borrowed value, or
// reads it after emit returned, shows up as a wrong result. Only emit's
// failure stops it. Batch failAt holds a key with a NUL. When set, returned
// runs after emit returns and the walker overwrites the batch buffers.
type lendingWalker struct {
	entries  []listing.Entry
	failAt   int
	returned func(ctx context.Context, number int, err error)
}

func (walker lendingWalker) Walk(ctx context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	var summary listing.WalkSummary
	keys := make([]byte, 0, 1<<16) // never grown, so every key lent is overwritten
	lent := make([]listing.Entry, 0, 37)
	sizes := make([]int64, 37)
	times := make([]time.Time, 37)
	classes := make([]string, 37)
	for start, number := 0, 0; start < len(walker.entries); start, number = start+37, number+1 {
		keys, lent = keys[:0], lent[:0]
		for index, entry := range walker.entries[start:min(start+37, len(walker.entries))] {
			key := entry.Key
			if number == walker.failAt && index == 0 {
				key = append(slices.Clip(key), 0)
			}
			keys = append(keys, key...)
			entry.Key = keys[len(keys)-len(key):]
			entry.Size = lendValue(sizes, index, entry.Size)
			entry.AllocatedBytes = nil
			if entry.Kind != listing.KindObject {
				entry.AllocatedBytes = new(*walker.entries[start+index].Size + 512)
			}
			entry.LastModified = lendValue(times, index, entry.LastModified)
			entry.StorageClass = lendValue(classes, index, entry.StorageClass)
			lent = append(lent, entry)
		}

		summary.Entries += int64(len(lent))
		err := emit(listing.WalkBatch{Entries: lent})
		for index := range keys {
			keys[index] = 0xff
		}
		for index := range sizes {
			sizes[index], times[index], classes[index] = -1, time.Time{}, "LENT"
		}
		if walker.returned != nil {
			walker.returned(ctx, number, err)
		}
		if err != nil {
			return summary, err
		}
	}

	return summary, nil
}

func lendValue[T any](buffer []T, index int, value *T) *T {
	if value == nil {
		return nil
	}
	buffer[index] = *value
	return &buffer[index]
}

// sampleEntries is a Bucket of objects, or a Filesystem of files, some of
// them hard-linked across folders, in key order: types and classes
// repeat across folders, and the largest sizes tie.
func sampleEntries(filesystem bool) []listing.Entry {
	random := rand.New(rand.NewPCG(1, 2))
	classes := []*string{new("STANDARD"), new("GLACIER"), nil, new("STANDARD_IA")}
	types := []string{"jpg", "JPG", "tar.gz", "txt", "", "parquet"}
	device := uint64(9)
	var entries []listing.Entry
	for top := range 8 {
		if filesystem {
			entries = append(entries, listing.Entry{Key: fmt.Appendf(nil, "p%d/", top), Kind: listing.KindDir, Size: new(int64(0))})
		}
		for mid := range 9 {
			if filesystem {
				entries = append(entries, listing.Entry{Key: fmt.Appendf(nil, "p%d/q%d/", top, mid), Kind: listing.KindDir, Size: new(int64(0))})
			}
			for file := range 90 {
				size := random.Int64N(1 << uint(random.IntN(34)))
				switch {
				case file%300 == 0:
					size = 40 << 30
				case file%41 == 0:
					size = 9 << 30
				}
				modified := published.Add(-time.Duration(random.IntN(5000)) * time.Hour)
				entry := listing.Entry{
					Key:          fmt.Appendf(nil, "p%d/q%d/n%03d.%s", top, mid, random.IntN(60), types[random.IntN(len(types))]),
					Kind:         listing.KindObject,
					Size:         &size,
					LastModified: &modified,
					StorageClass: classes[random.IntN(len(classes))],
				}
				if file%7 == 0 {
					entry.LastModified = nil
				}
				entry.Key = fmt.Appendf(entry.Key, "-%d", file)
				if filesystem {
					links := uint32(1)
					inode := uint64(top*10000 + mid*100 + file)
					if file%13 == 0 {
						links, inode = 2, uint64(file)
					}
					entry.Kind, entry.StorageClass = listing.KindFile, nil
					entry.Device, entry.Inode, entry.Links = &device, &inode, &links
				}
				entries = append(entries, entry)
			}
		}
	}

	return entries
}

// holdCounts runs every pooled count through around, on the tally's
// goroutine, with the batch's number in the order the pool was handed the
// batches: a pool of n tallies hands tally t batches t, t+n, t+2n and so
// on, in order (TestPooledTalliesDoNotDependOnSchedule).
func holdCounts(t *testing.T, around func(number int, batch Batch, count func() error) error) {
	t.Cleanup(func() { startPool = startBatchPool })
	startPool = func(ctx context.Context, tallies int, count func(int, Batch) error) *batchPool {
		counted := make([]int, tallies)
		return startBatchPool(ctx, tallies, func(tally int, batch Batch) error {
			number := counted[tally]*tallies + tally
			counted[tally]++
			return around(number, batch, func() error { return count(tally, batch) })
		})
	}
}

// TestPooledDeliveryMatchesOneWorker computes the same reports of a Bucket
// and of a Filesystem listing with no bounds in one tally and in several,
// which a pool counts at once and merges. No tally counts a batch before
// the walk has returned from handing it over and overwritten what it lent.
// Every part must come out the same.
func TestPooledDeliveryMatchesOneWorker(t *testing.T) {
	registrations := []Registration{
		{Path: "p0/", Description: "zero", Tags: map[string]string{"team": "red", "tier": "hot"}},
		{Path: "p0/q3/", Tags: map[string]string{"team": "blue"}},
		{Path: "p1/", Tags: map[string]string{"team": "red"}},
		{Path: "p7/q2/", Description: "cold", Tags: map[string]string{"tier": "cold"}},
	}
	full := Request{
		Parts:         AllParts,
		Registrations: registrations,
		ChildDepth:    2,
		Largest:       true,
		Reference:     published,
		ClassMinimums: map[string]int64{"STANDARD_IA": 128 << 10},
	}
	scoped := full
	scoped.Scope, scoped.ChildDepth, scoped.Largest = "p0/", 3, false
	scoped.Filter = Filter{Tags: []TagFilter{{Key: "team", Value: "red"}}}
	lean := Request{Registrations: registrations, Reference: published}
	measured := full
	measured.FilesystemMeasures, measured.Components = true, true

	for _, test := range []struct {
		name     string
		scanner  func(Walker) Scanner
		fs       bool
		requests []Request
	}{
		{"bucket", Walked, false, []Request{lean, full, scoped}},
		{"filesystem", func(walker Walker) Scanner { return WalkedLengths(walker, nil) }, true, []Request{measured}},
	} {
		entries := sampleEntries(test.fs)
		for index, request := range test.requests {
			compute := func(workers int) Result {
				t.Helper()
				defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(workers))
				overwritten := make([]chan struct{}, (len(entries)+36)/37)
				for number := range overwritten {
					overwritten[number] = make(chan struct{})
				}
				holdCounts(t, func(number int, _ Batch, count func() error) error {
					<-overwritten[number]
					return count()
				})
				walker := lendingWalker{entries: entries, failAt: -1, returned: func(_ context.Context, number int, _ error) {
					close(overwritten[number])
				}}
				run := Run{Objects: test.scanner(walker), ID: "run", PublishedAt: published}
				result, err := Compute(t.Context(), run, request)
				if err != nil {
					t.Fatalf("%s request %d on %d workers: %v", test.name, index, workers, err)
				}
				return result
			}

			one := canonical(compute(1))
			if request.Largest && len(one.Heaviest.Files) == 0 {
				t.Fatalf("%s request %d: no file holds 1/200 of the scope", test.name, index)
			}
			if many := canonical(compute(8)); !reflect.DeepEqual(one, many) {
				t.Fatalf("%s request %d: one worker\n%+v\nmany workers\n%+v", test.name, index, one, many)
			}
		}
	}
}

// canonical is result as a reader sees it: the folders below the listed
// children by label, which a Result leaves in no order, and only the
// Heaviest.Files that hold 1/200 of the scope, which a Result may follow
// with any smaller ones.
func canonical(result Result) Result {
	var sortFolders func([]Folder)
	sortFolders = func(folders []Folder) {
		for index := range folders {
			slices.SortFunc(folders[index].Children, func(left, right Folder) int {
				return strings.Compare(left.Label, right.Label)
			})
			sortFolders(folders[index].Children)
		}
	}
	sortFolders(result.Children)

	if result.Heaviest != nil {
		floor := LargestFloor(result.Scoped.Bytes)
		result.Heaviest.Files = slices.DeleteFunc(result.Heaviest.Files, func(file HeavyFile) bool {
			return file.Measure.Bytes < floor
		})
	}
	return result
}

// TestPooledDeliveryStopsAtFirstFailure puts a NUL key in batch 20 of a
// pooled walk and holds the walk until the count has failed: the next
// handover is refused with that failure, the walk stops there, and Compute
// returns it.
func TestPooledDeliveryStopsAtFirstFailure(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(8))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	const failAt = 20
	batches := 0
	var refused error
	walker := lendingWalker{entries: sampleEntries(false), failAt: failAt, returned: func(ctx context.Context, number int, err error) {
		batches++
		switch number {
		case failAt:
			<-ctx.Done() // the count of the batch has failed
		case failAt + 1:
			refused = err
		}
	}}
	_, err := Compute(ctx, Run{Objects: Walked(walker), ID: "run", PublishedAt: published}, Request{Parts: AllParts})
	if !errors.Is(err, ErrInvalidObject) {
		t.Fatalf("err = %v, want %v", err, ErrInvalidObject)
	}
	if !errors.Is(refused, ErrInvalidObject) {
		t.Fatalf("the handover after the failure returned %v, want %v", refused, ErrInvalidObject)
	}
	if batches != failAt+2 {
		t.Fatalf("the walk handed over %d batches, want %d", batches, failAt+2)
	}
}

// partsWalker hands each of its parts over as one batch.
type partsWalker [][]listing.Entry

func (parts partsWalker) Walk(_ context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	var summary listing.WalkSummary
	for _, part := range parts {
		summary.Entries += int64(len(part))
		if err := emit(listing.WalkBatch{Entries: part}); err != nil {
			return summary, err
		}
	}
	return summary, nil
}

// TestPooledTalliesDoNotDependOnSchedule counts, on two tallies, one batch
// that fills a tally's types and folders to their limits, a small
// batch, and a last batch with the largest object, under two schedules:
// the first batch counted before the second, or after it. Each batch goes
// to the tally serial counting gives it whichever runs first, so what the
// full tally drops of the last batch is the same.
func TestPooledTalliesDoNotDependOnSchedule(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	object := func(key string, size int64) listing.Entry {
		return listing.Entry{Key: []byte(key), Kind: listing.KindObject, Size: &size, LastModified: new(published.Add(-time.Hour))}
	}
	var full []listing.Entry
	for index := range rollupGroupLimit {
		label := []byte("AAAAA")
		for place, value := len(label)-1, index; value > 0; place, value = place-1, value/26 {
			label[place] = byte('A' + value%26)
		}
		full = append(full, object(fmt.Sprintf("p/%s/Q.%s", label, label), 1))
	}
	parts := partsWalker{full, {object("p/a/x.txt", 1)}, {object("p/hot/Q.HOT", 9999)}}
	request := Request{Parts: AllParts, ChildDepth: 2, Reference: published}

	compute := func(order ...int) Result {
		t.Helper()
		counted := make(map[string]chan struct{}, len(order))
		after := map[string]chan struct{}{}
		var previous chan struct{}
		for _, part := range order {
			key := string(parts[part][0].Key)
			counted[key], after[key] = make(chan struct{}), previous
			previous = counted[key]
		}
		holdCounts(t, func(_ int, batch Batch, count func() error) error {
			key := string(batch.Key(0))
			if wait := after[key]; wait != nil {
				<-wait
			}
			defer close(counted[key])
			return count()
		})
		result, err := Compute(t.Context(), Run{Objects: Walked(parts), ID: "run", PublishedAt: published}, request)
		if err != nil {
			t.Fatal(err)
		}
		return canonical(result)
	}

	first, second := compute(0, 1, 2), compute(1, 0, 2)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("the results differ: top types %v vs %v", first.Types.Top, second.Types.Top)
	}
}

// lentBatch is one row lent as memoryRun lends it; reading its length runs
// onRead first.
type lentBatch struct {
	memoryBatch
	onRead func()
}

func (batch lentBatch) Len() int {
	batch.onRead()
	return batch.memoryBatch.Len()
}

func oneBatch(onRead func()) Batch {
	return lentBatch{memoryBatch: lendBatch([]testRow{row("a", 1, time.Hour, "")}, nil), onRead: onRead}
}

// TestBatchPoolReturnsCancellationAfterTheWalk cancels the caller while
// both tallies count and a third batch waits, after the walk succeeded:
// wait returns the cancellation, whether the counts then succeed or fail.
func TestBatchPoolReturnsCancellationAfterTheWalk(t *testing.T) {
	for _, counted := range []error{nil, errors.New("count failed")} {
		ctx, cancel := context.WithCancel(t.Context())
		entered, release := make(chan struct{}, 3), make(chan struct{})
		pool := startBatchPool(ctx, 2, func(int, Batch) error {
			entered <- struct{}{}
			<-release
			return counted
		})
		for range 3 {
			if err := pool.deliver(oneBatch(func() {})); err != nil {
				t.Fatal(err)
			}
		}
		<-entered
		<-entered
		cancel()
		close(release)
		if err := pool.wait(nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("counts returning %v: err = %v, want %v", counted, err, context.Canceled)
		}
	}
}

// TestBatchPoolKeepsTheWalksFailure fails a count only after wait has
// recorded the walk's own failure: wait returns the walk's.
func TestBatchPoolKeepsTheWalksFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	read := errors.New("read failed")
	entered := make(chan struct{})
	var pool *batchPool
	pool = startBatchPool(ctx, 2, func(int, Batch) error {
		close(entered)
		<-pool.ctx.Done()
		return errors.New("count failed")
	})
	if err := pool.deliver(oneBatch(func() {})); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("counter never entered before wait")
	}
	if err := pool.wait(read); err != read {
		t.Fatalf("err = %v, want %v", err, read)
	}
}

// TestBatchPoolRefusesABatchAfterCancellation cancels the caller while a
// batch is copied, and again before a batch with free room is handed over:
// neither is queued.
func TestBatchPoolRefusesABatchAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	pool := startBatchPool(ctx, 2, func(int, Batch) error {
		t.Error("counted a batch handed over after cancellation")
		return nil
	})
	if err := pool.deliver(oneBatch(cancel)); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled during the copy: err = %v, want %v", err, context.Canceled)
	}
	if err := pool.deliver(oneBatch(func() {})); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled before: err = %v, want %v", err, context.Canceled)
	}
	if err := pool.wait(nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait: err = %v, want %v", err, context.Canceled)
	}
}

type walkFunc func(context.Context, listing.WalkRequest, func(listing.WalkBatch) error) (listing.WalkSummary, error)

func (walk walkFunc) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	return walk(ctx, request, emit)
}

func linkedEntry(key string, inode uint64) listing.Entry {
	entry := localEntry(key, 1, new(uint64(2)))
	entry.Inode, entry.Links = &inode, new(uint32(2))
	return entry
}

func limitLinkedFiles(t *testing.T) {
	t.Helper()
	previous := MaxLinkedFiles
	MaxLinkedFiles = 1
	t.Cleanup(func() { MaxLinkedFiles = previous })
}

// The service embeds MountedObjects in a scanner that tracks contributors.
type embeddedMounted struct{ *MountedObjects }

func TestMountedRefusalNamesSecondInput(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	limitLinkedFiles(t)
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		holdCounts(t, func(number int, _ Batch, count func() error) error {
			if number == 0 {
				close(entered)
				<-release
			}
			return count()
		})
		objects := embeddedMounted{Mounted([]Mount{
			{Objects: Walked(entryWalker{linkedEntry("first", 1)})},
			{Path: "second/", Objects: Walked(entryWalker{linkedEntry("last", 2)})},
		})}

		result := make(chan error, 1)
		go func() {
			_, err := Compute(t.Context(), Run{Objects: objects, PublishedAt: published}, Request{})
			result <- err
		}()
		<-entered
		// Without the mount barrier, the second count can claim its inode
		// while the first is still held. Wait for all runnable work.
		synctest.Wait()
		close(release)

		var limit MultiNameLimitError
		if err := <-result; !errors.As(err, &limit) || limit.InputIndex() != 1 {
			t.Fatalf("err = %v, input = %d, want linked-file refusal for input 1", err, limit.InputIndex())
		}
	})
}

func TestBoundsRescanKeepsCountRefusal(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	limitLinkedFiles(t)
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		holdCounts(t, func(number int, _ Batch, count func() error) error {
			if number == 0 {
				select {
				case <-entered: // a retry does not need a hold
				default:
					close(entered)
					<-release
				}
			}
			return count()
		})
		first, second := linkedEntry("foreign/a", 1), linkedEntry("foreign/b", 2)
		dir := localEntry("foreign/", 1, new(uint64(2)))
		entries := entryWalker{dir, first, second}
		walker := walkFunc(func(_ context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			summary := listing.WalkSummary{Entries: 3}
			if err := emit(listing.WalkBatch{Entries: []listing.Entry{first, second}}); err != nil {
				return summary, err
			}
			<-entered
			return summary, emit(listing.WalkBatch{Entries: []listing.Entry{dir}})
		})
		objects := WalkedFilesystem(walker, NewBounds(entries, new(uint64(1))))

		result := make(chan error, 1)
		go func() {
			_, err := Compute(t.Context(), Run{Objects: objects, PublishedAt: published}, Request{})
			result <- err
		}()
		<-entered
		// Let the walk find the boundary and reach the pool's wait while
		// the count that will refuse the pass is still held.
		synctest.Wait()
		close(release)

		var limit MultiNameLimitError
		if err := <-result; !errors.As(err, &limit) {
			t.Fatalf("err = %v, want linked-file refusal before bounds rescan", err)
		}
	})
}

func TestWalkValidationFailureWinsDuringUnwind(t *testing.T) {
	t.Run("direct", func(t *testing.T) {
		checkWalkValidationFailureDuringUnwind(t, func(objects Scanner) Scanner { return objects })
	})
	t.Run("wrapped", func(t *testing.T) {
		checkWalkValidationFailureDuringUnwind(t, func(objects Scanner) Scanner {
			return embeddedMounted{Mounted([]Mount{{Objects: objects}})}
		})
	})
}

func checkWalkValidationFailureDuringUnwind(t *testing.T, wrap func(Scanner) Scanner) {
	t.Helper()
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	entered, release := make(chan struct{}), make(chan struct{})
	holdCounts(t, func(_ int, _ Batch, count func() error) error {
		close(entered)
		<-release
		return count()
	})
	walker := walkFunc(func(ctx context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
		summary := listing.WalkSummary{Entries: 2}
		poison := linkedEntry("bad\x00key", 1)
		if err := emit(listing.WalkBatch{Entries: []listing.Entry{poison}}); err != nil {
			return summary, err
		}
		<-entered

		unidentified := localEntry("no-identity", 1, nil)
		unidentified.Links = nil
		err := emit(listing.WalkBatch{Entries: []listing.Entry{unidentified}})
		close(release)
		<-ctx.Done() // The held count has failed, or emit recorded its error.
		return summary, err
	})

	objects := wrap(WalkedLengths(walker, nil))
	_, err := Compute(t.Context(), Run{Objects: objects, PublishedAt: published}, Request{})
	if !errors.Is(err, ErrIdentityUnknown) {
		t.Fatalf("err = %v, want %v from walk validation", err, ErrIdentityUnknown)
	}
}

// concurrentWalker hands its entries over as lendingWalker does, in
// shares that goroutines hand over at once when the walk asks for
// ConcurrentEmit, each lending from buffers of its own. The first share
// waits for a second to reach emit, so the shares overlap instead of
// finishing one after another.
type concurrentWalker struct {
	t       *testing.T
	entries []listing.Entry
	shares  int
}

func (walker concurrentWalker) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	if !request.ConcurrentEmit {
		walker.t.Error("the walk was not asked to hand batches over concurrently")
		return lendingWalker{entries: walker.entries, failAt: -1}.Walk(ctx, request, emit)
	}

	var begun atomic.Int32
	together := make(chan struct{})
	held := func(batch listing.WalkBatch) error {
		if begun.Add(1) == 2 {
			close(together)
		}
		select {
		case <-together:
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			walker.t.Error("no second batch was handed over while the first was held")
		}
		return emit(batch)
	}

	size := (len(walker.entries) + walker.shares - 1) / walker.shares
	summaries := make([]listing.WalkSummary, walker.shares)
	errs := make([]error, walker.shares)
	var group sync.WaitGroup
	for share := range walker.shares {
		group.Go(func() {
			part := walker.entries[min(share*size, len(walker.entries)):min((share+1)*size, len(walker.entries))]
			summaries[share], errs[share] = lendingWalker{entries: part, failAt: -1}.Walk(ctx, request, held)
		})
	}
	group.Wait()

	var summary listing.WalkSummary
	for share := range walker.shares {
		summary.Entries += summaries[share].Entries
	}
	return summary, errors.Join(errs...)
}

// TestConcurrentHandoverMatchesSerial computes the same reports of a
// Bucket, and of a Filesystem listing with directories on another device
// in every share of the walk, whether the walk hands its batches over
// from one goroutine or from several at once: each handover keeps its own
// class cache and kept entries, Bounds takes them from several goroutines,
// and each tally counts the Bucket's folder markers in its own batches.
func TestConcurrentHandoverMatchesSerial(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(8))
	request := Request{
		Parts:         AllParts,
		ChildDepth:    2,
		Largest:       true,
		Reference:     published,
		ClassMinimums: map[string]int64{"STANDARD_IA": 128 << 10},
	}
	device := uint64(9)
	for _, test := range []struct {
		name    string
		fs      bool
		scanner func(entries []listing.Entry, walker Walker) Scanner
	}{
		{"bucket", false, func(_ []listing.Entry, walker Walker) Scanner { return Walked(walker) }},
		{"filesystem with bounds", true, func(entries []listing.Entry, walker Walker) Scanner {
			return WalkedFilesystem(walker, NewBounds(entryWalker(entries), &device))
		}},
	} {
		entries := sampleEntries(test.fs)
		if !test.fs {
			// A folder marker before each top folder's objects.
			var marked []listing.Entry
			for _, entry := range entries {
				top, _, _ := strings.Cut(string(entry.Key), "/")
				if n := len(marked); n == 0 || !strings.HasPrefix(string(marked[n-1].Key), top+"/") {
					marked = append(marked, listing.Entry{Key: []byte(top + "/"), Kind: listing.KindObject, Size: new(int64(0))})
				}
				marked = append(marked, entry)
			}
			entries = marked
		}
		if test.fs {
			// The directories are on the listing's device, but for the
			// mounts p5/ and each pN/q4/, which Bounds cuts out with what
			// lies under them: eight, as p5/q4/ is under p5/.
			foreign := uint64(10)
			for index := range entries {
				switch key := string(entries[index].Key); {
				case key == "p5/" || strings.HasSuffix(key, "/q4/"):
					entries[index].Device = &foreign
				case entries[index].Kind == listing.KindDir:
					entries[index].Device = &device
				}
			}
		}
		compute := func(walker Walker) Result {
			t.Helper()
			result, err := Compute(t.Context(), Run{Objects: test.scanner(entries, walker), ID: "run", PublishedAt: published}, request)
			if err != nil {
				t.Fatalf("%s: %v", test.name, err)
			}
			return canonical(result)
		}

		serial := compute(lendingWalker{entries: entries, failAt: -1})
		if serial.Total.Objects == 0 || test.fs && serial.NestedMountCount != 8 || !test.fs && serial.TotalMarkers != 8 {
			t.Fatalf("%s: %d objects, %d nested mounts, %d folder markers; want some objects, 8 mounts in the filesystem and 8 markers in the Bucket",
				test.name, serial.Total.Objects, serial.NestedMountCount, serial.TotalMarkers)
		}
		concurrent := compute(concurrentWalker{t: t, entries: entries, shares: 4})
		if !reflect.DeepEqual(serial, concurrent) {
			t.Fatalf("%s: serial\n%+v\nconcurrent\n%+v", test.name, serial, concurrent)
		}
	}
}

// TestBatchPoolReusesOwnedBatches scans again with the owned batches a
// finished scan gave back, so a report does not grow its copies anew.
func TestBatchPoolReusesOwnedBatches(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops items at random in race builds")
	}
	// Two collections empty the pool of what earlier tests left there.
	runtime.GC()
	runtime.GC()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	// A listing's batch of 1024 entries fits what an owned batch keeps
	// (ownedKeep).
	entries := sampleEntries(false)[:1024]
	batch := entryBatch{entries: entries, classes: map[string][]byte{}}
	scan := func() {
		// Two tallies take eight owned batches, and the scan fills each.
		pool := startBatchPool(t.Context(), 2, func(int, Batch) error { return nil })
		for range 8 {
			if err := pool.deliver(batch); err != nil {
				t.Fatal(err)
			}
		}
		if err := pool.wait(nil); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	// A scan's own pool, channels and goroutines allocate about 30 times;
	// growing eight copies of 1024 rows again allocates over 250.
	if allocations := testing.AllocsPerRun(20, scan); allocations > 64 {
		t.Fatalf("a scan allocated %.0f times; want at most 64, reusing the owned batches", allocations)
	}

	// The whole sample's 6,480 rows outgrow ownedKeep, so each scan grows
	// its copies again.
	batch.entries = sampleEntries(false)
	scan()
	if allocations := testing.AllocsPerRun(5, scan); allocations <= 64 {
		t.Fatalf("a scan of batches past ownedKeep allocated %.0f times; want more than 64, keeping none", allocations)
	}
}
