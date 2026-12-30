// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"

	"github.com/varveio/swath/reader/listing"
)

// ErrInvalidObject reports an object of a damaged run, which the usage report
// cannot count: a key that holds a NUL, which no path can carry and
// reporting would invent, or an object with no size.
var ErrInvalidObject = errors.New("usage: invalid object")

// errRescan is a Scanner's request to count its scope again: it found,
// after handing objects over, a place the count must stop at, and will
// leave out what lies below it from now on (walkedObjects).
var errRescan = errors.New("usage: count the scope again")

// scan counts every object under the first plan's scope for each of plans,
// and returns the merged tally of each. The scope of every other plan must
// hold exactly the objects of the first's. The batches objects hands over
// from up to GOMAXPROCS readers go into GOMAXPROCS tallies of each plan at
// once. Each tally counts the batches serial counting would give it in the
// order they were handed over (batchPool), so for a walk that hands them
// over in a fixed order (one reader) the merged figures do not depend on
// the schedule. A parallel walk hands them over in the order its readers finish them, so where a tally drops data
// at a limit, what it drops can vary from one scan to the next. The names
// of hard-linked files are held back and counted after the merge in key
// order (linkedNames), so the smallest name of a file is the one each
// figure counts, as in a refresh, whatever order the readers hand them
// over in. The first failure stops the scan; a scanner that asks for it
// counts the scope again with fresh tallies.
//
// DuckDB: read_parquet and the WHERE clause in the view; the engine schedules
// the work itself.
func scan(ctx context.Context, objects Scanner, plans ...*scanPlan) ([]*tally, error) {
	for {
		merged, err := scanOnce(ctx, objects, plans)
		if !errors.Is(err, errRescan) {
			return merged, err
		}
	}
}

// planTallies are one plan's tallies in a scan, one for each worker, and the
// hard-linked names held back from them.
type planTallies struct {
	workers []*tally
	linked  *linkedNames
}

func scanOnce(ctx context.Context, objects Scanner, plans []*scanPlan) ([]*tally, error) {
	workers := runtime.GOMAXPROCS(0)
	planned := make([]planTallies, len(plans))
	for at, plan := range plans {
		planned[at] = planTallies{workers: make([]*tally, workers), linked: &linkedNames{inodes: map[FileID]struct{}{}}}
		for index := range planned[at].workers {
			planned[at].workers[index] = newTally(plan)
		}
	}

	pool := startPool(ctx, workers, func(index int, batch Batch) error {
		for _, tallies := range planned {
			if err := countBatch(batch, tallies.workers[index], tallies.linked); err != nil {
				return err
			}
		}
		return nil
	})
	scanCtx := context.WithValue(pool.ctx, walkFailureKey{}, pool.cancel)
	if err := pool.wait(objects.ScanBatches(scanCtx, plans[0].scope, workers, pool.deliver)); err != nil {
		return nil, err
	}

	// In the order serial counting leaves them: from the tally after the
	// last batch's.
	next := int(pool.delivered.Load())
	merged := make([]*tally, len(planned))
	for at, tallies := range planned {
		merged[at] = tallies.workers[next%workers]
		for step := 1; step < workers; step++ {
			merged[at].merge(tallies.workers[(next+step)%workers])
		}
		for _, item := range tallies.linked.inKeyOrder() {
			merged[at].add(item)
		}
	}

	return merged, nil
}

type folderIssueBatch interface {
	folderIssue(int) FolderIssue
}

// countBatch adds one batch of objects to counts and holds back the names
// of hard-linked files in linked. The scan has already refused a negative
// size and an out-of-range time; a missing length is unknownLength, a
// missing modification time is unknown, and a missing storage class is
// counted with an empty one.
// Nothing borrowed from the batch outlives the call: the tally and linked
// copy what they keep.
func countBatch(batch Batch, counts *tally, linked *linkedNames) error {
	issues, _ := batch.(folderIssueBatch)
	if counts.markers != nil {
		counts.markers.start()
		defer counts.markers.end()
	}
	for index := range batch.Len() {
		key := batch.Key(index)
		if bytes.IndexByte(key, 0) >= 0 {
			return fmt.Errorf("%w: a key holds a NUL", ErrInvalidObject)
		}

		item := object{key: key, size: batch.Size(index)}
		item.modified, item.dated = batch.LastModified(index)
		item.class, _ = batch.StorageClass(index)
		item.kind, item.entry = batch.Kind(index)
		if item.entry {
			item.identity = batch.Identity(index)
			if issues != nil {
				item.issue = issues.folderIssue(index)
			}
		}
		if item.identity.Linked {
			if err := linked.keep(item); err != nil {
				return err
			}
			continue
		}

		counts.add(item)
	}
	if counts.children.over || counts.next.over || counts.deeper.over {
		return ErrFolderLimit
	}

	return nil
}

// ErrSizeOverflow is a Tally's refusal of rows whose lengths, or whose
// space on disk, add up past what a figure can hold.
var ErrSizeOverflow = errors.New("usage: sizes add up past the largest figure")

// Tally counts the rows its caller reads, on one goroutine, into the
// figures Compute gives the scope "" with no filter or registration: Total,
// NonFiles, Direct and every folder in Children. A reader that walks a
// scope for its own ends counts it by these rules with no second walk.
// bytes and allocated add up every row's length and space on disk, which
// no figure exceeds, so that a figure that would overflow is refused.
type Tally struct {
	counts           *tally
	linked           linkedNames
	classes          map[string][]byte
	bytes, allocated int64
}

// NewTally returns an empty Tally.
func NewTally() *Tally {
	plan := newScanPlan(Run{}, Request{FilesystemMeasures: true}, newRegistry(nil, true, false), "")
	return &Tally{counts: newTally(plan), linked: linkedNames{inodes: map[FileID]struct{}{}}, classes: map[string][]byte{}}
}

// AddObject counts a Bucket's object of size, or unknownLength.
func (counts *Tally) AddObject(key []byte, size int64) error {
	if err := counts.add(&counts.bytes, size); err != nil {
		return err
	}
	counts.counts.add(object{key: key, size: size})
	return nil
}

// AddEntries counts Filesystem entries as WalkedLengths does, bounds
// telling the directories on another device. Each must be Identified: one
// that is not refuses the batch (ErrIdentityUnknown).
func (counts *Tally) AddEntries(entries []listing.Entry, bounds *Bounds) error {
	batch := entryBatch{lengths: true, entries: entries, classes: counts.classes, bounds: bounds}
	if err := batch.check(); err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Size != nil {
			if err := counts.add(&counts.bytes, *entry.Size); err != nil {
				return err
			}
		}
		if entry.AllocatedBytes != nil {
			if err := counts.add(&counts.allocated, *entry.AllocatedBytes); err != nil {
				return err
			}
		}
	}
	return countBatch(batch, counts.counts, &counts.linked)
}

// Merge adds to counts the objects other counted, other having counted
// objects of the same Bucket listing that counts did not, as the lanes of
// one read do; other is not to be used after. It refuses sums past the
// largest figure with ErrSizeOverflow, changing nothing. A Filesystem's
// tallies do not merge: the names of a file with several that they hold
// back for Result are not added up.
func (counts *Tally) Merge(other *Tally) error {
	if len(counts.linked.items) > 0 || len(other.linked.items) > 0 {
		return errors.New("usage: a Filesystem's tallies do not merge")
	}
	bytes, allocated := counts.bytes, counts.allocated
	if err := counts.add(&bytes, other.bytes); err != nil {
		return err
	}
	if err := counts.add(&allocated, other.allocated); err != nil {
		return err
	}
	counts.bytes, counts.allocated = bytes, allocated
	counts.counts.merge(other.counts)
	return nil
}

// add adds size, where it is known, to sum, or refuses it with
// ErrSizeOverflow.
func (counts *Tally) add(sum *int64, size int64) error {
	if size <= 0 {
		return nil
	}
	if *sum > math.MaxInt64-size {
		return ErrSizeOverflow
	}
	*sum += size
	return nil
}

// Result counts the hard-linked names in key order, as scan does, and
// returns the figures. It is called once.
func (counts *Tally) Result() Result {
	for _, item := range counts.linked.inKeyOrder() {
		counts.counts.add(item)
	}
	return counts.counts.result(Request{TopChildren: math.MaxInt}, "")
}

// FoldersOverlap reports, after Result, whether Direct and the immediate
// children count any hard-linked entry in more than one of them.
func (counts *Tally) FoldersOverlap() bool {
	return counts.counts.overlap
}

// Identified reports whether a refresh's tally counts a Filesystem entry
// (Identity).
func Identified(entry listing.Entry) bool {
	return identifiedEntry(&entry).Counted
}
