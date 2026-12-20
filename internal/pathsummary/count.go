// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
)

// countedFolders bounds the immediate folders a count on lanes keeps the
// files of each row under (laneState.matchedCap): the 4,096 first by
// name, about 1 MB a lane at most with 50 rows, whatever the folders of
// the scope. The 32 folders a summary names and the branches it hints at
// are among them unless the scope has more; then the summary says its
// folders are capped and hints at no branch it did not keep.
const countedFolders = 4096

// ScopeFigures are what a count on lanes takes from the figures of the
// same read rather than counting them again: the scope's files, those
// directly in it, any non-file space (Others), its immediate folders
// (Children), and whether hard-linked entries overlap across folders.
type ScopeFigures struct {
	Total, Direct  Measure
	Others         Measure
	Children       []ScopeFolder
	FoldersOverlap bool
}

// Count is the exact count of a Bucket listing against Rules on any
// number of lanes (Rules.Count): each lane counts the files it is given,
// and Summary merges them into what Recount gives when one lane reads
// them all in key order, given the scope's figures. The rows are shared
// by the lanes and read only. Its memory is bounded by the rows and
// countedFolders, not by the files or folders of the scope.
type Count struct {
	rules            *Rules
	models, baseline []*model
	files            int64

	mu     sync.Mutex
	lanes  []*CountLane
	merged *CountLane
	done   bool
}

// CountLane counts one lane's files of a Count. It is not safe for
// concurrent use; each goroutine takes a lane of its own.
type CountLane struct {
	state *laneState
	count *Count
}

// UnknownCount may be passed to Rules.Count or Rules.Recount when the total
// number of files in a stream is not known ahead of time. Numeric range
// evidence remains bounded by rangeChunks rather than an upfront file bound.
const UnknownCount int64 = -1

// unboundedScopeNames is the largest scopeNames bound that does not overflow
// when rangeChunkSize is added, disabling the upfront file-count span cutoff
// while preserving rangeChunks as the memory ceiling.
const unboundedScopeNames uint64 = math.MaxUint64 - rangeChunkSize

func scopeBound(files int64) uint64 {
	if files == UnknownCount {
		return unboundedScopeNames
	}
	return uint64(max(files, 0))
}

// Count returns an empty count against the rules of a listing of at most
// files files under the scope, such as the files of the whole listing: the
// bound lets a numeric field give up the evidence of a continuous range as
// soon as two of its values are further apart than any range of that many
// files can be. A count with files >= 0 that reads more files fails, and
// values below UnknownCount fail. Passing UnknownCount removes the upfront
// file bound while keeping rangeChunks as the memory ceiling (which can
// report an exact Missing count for sparse gaps fitting in rangeChunks that
// a bounded Count or Compute would leave nil).
func (r *Rules) Count(files int64) *Count {
	models, baseline := r.fresh()
	return &Count{rules: r, models: models, baseline: baseline, files: files}
}

// Lane returns a lane of its own for one goroutine.
func (c *Count) Lane() *CountLane {
	l := c.newLane()
	c.mu.Lock()
	c.lanes = append(c.lanes, l)
	c.mu.Unlock()
	return l
}

func (c *Count) newLane() *CountLane {
	open := func(rows int) *laneState {
		state := lane(rows)
		state.matched = map[string]*routeMeasures{}
		state.matchedCap = countedFolders
		state.directory.scopeNames = scopeBound(c.files)
		return state
	}
	state := open(len(c.models))
	if c.baseline != nil {
		state.baseline, state.baselineModels = open(len(c.baseline)), c.baseline
	}
	return &CountLane{state: state, count: c}
}

// Add counts one file: its whole key, in the rules' scope, and its size or
// UnknownLength. The key may be borrowed: what the lane keeps of it is
// copied.
func (l *CountLane) Add(key string, size int64) error {
	rel, ok := strings.CutPrefix(key, l.count.rules.prefix)
	if !ok {
		return fmt.Errorf("key %q is outside the scope %q", key, l.count.rules.prefix)
	}
	m, err := fileMeasure(size, 0)
	if err != nil {
		return err
	}
	if err := l.state.record(context.Background(), rel, m, l.count.models); err != nil {
		return err
	}
	l.state.recorded++
	return nil
}

// Fold adds a lane that adds no more to the count's merged lanes, so that
// a reader keeps no more lanes open than it reads on at once; the lane is
// not used after. Lanes fold in any order.
func (c *Count) Fold(l *CountLane) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.Index(c.lanes, l)
	if c.done || i < 0 {
		return errors.New("a lane of another count, or folded already")
	}
	c.lanes = slices.Delete(c.lanes, i, i+1)
	c.fold(l)
	return nil
}

// fold adds l to the merged lanes.
func (c *Count) fold(l *CountLane) {
	l.state.directory.flush(c.models, l.state.models)
	if l.state.baseline != nil {
		l.state.baseline.directory.flush(c.baseline, l.state.baseline.models)
	}
	if c.merged == nil {
		c.merged = l
		return
	}
	c.merged.state.merge(l.state)
}

// Summary merges the lanes and gives the scope's summary, as Recount gives
// it, with the scope's figures as the same read counted them. It is called
// once, when no lane adds any more.
func (c *Count) Summary(ctx context.Context, scope ScopeFigures) (Summary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return Summary{}, errors.New("a count is summarized once")
	}
	c.done = true
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	for _, l := range c.lanes {
		c.fold(l)
	}
	c.lanes = nil
	if c.merged == nil {
		c.merged = c.newLane()
	}
	state := c.merged.state
	if c.files < UnknownCount {
		return Summary{}, fmt.Errorf("invalid file bound %d", c.files)
	}
	if c.files >= 0 && state.recorded > c.files {
		return Summary{}, fmt.Errorf("a count of at most %d files read %d", c.files, state.recorded)
	}

	if scope.FoldersOverlap {
		state.reasons[folderOverlap] = true
		if state.baseline != nil {
			state.baseline.reasons[folderOverlap] = true
		}
	}
	frame := c.rules.frame(false)
	frame.EntriesRead = state.recorded
	frame.Total, frame.Direct, frame.Others = scope.Total, scope.Direct, scope.Others
	return c.rules.answer(frame, scope.Children, state, c.models, c.baseline)
}

// merge adds the count of another lane of the same read, whose directory
// was flushed, to l's.
func (l *laneState) merge(o *laneState) {
	for child, routes := range o.matched {
		into := l.matched[child]
		if into == nil {
			if !l.admit(child) {
				continue
			}
			l.matched[child] = routes
			continue
		}
		for _, r := range *routes {
			into.add(r.route, r.m)
		}
	}
	l.matchedCapped = l.matchedCapped || o.matchedCapped
	l.loose.merge(&o.loose)
	for why := range o.reasons {
		l.reasons[why] = true
	}
	addM(&l.descriptor, o.descriptor)
	l.recorded += o.recorded
	l.unnamed += o.unnamed
	for _, x := range o.descs {
		l.descs.add(*x, DescriptorCap)
	}
	for _, x := range o.largest {
		l.largest = topLargest(l.largest, x, 4)
	}
	for i := range l.models {
		l.models[i].merge(&o.models[i])
	}
	if l.baseline != nil {
		l.baseline.merge(o.baseline)
	}
	l.overlap = l.overlap || o.overlap
}
