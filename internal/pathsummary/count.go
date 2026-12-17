// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/varveio/varve/internal/usage"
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
// directly in it as a usage report counts them (usage.BucketDirect), and
// its immediate folders, each with every file under it.
type ScopeFigures struct {
	Total, Direct Measure
	Children      []usage.Folder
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

// Count returns an empty count against the rules of a listing of at most
// files files under the scope, such as the files of the whole listing: the
// bound lets a numeric field give up the evidence of a continuous range as
// soon as two of its values are further apart than any range of that many
// files can be. A count that reads more files fails.
func (r *Rules) Count(files int64) *Count {
	models, baseline := r.fresh()
	return &Count{rules: r, models: models, baseline: baseline, files: max(files, 0)}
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
		state.directory.scopeNames = uint64(c.files)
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
	return c.fold(l)
}

// fold adds l to the merged lanes.
func (c *Count) fold(l *CountLane) error {
	l.state.directory.flush(c.models, l.state.models)
	if l.state.baseline != nil {
		l.state.baseline.directory.flush(c.baseline, l.state.baseline.models)
	}
	if c.merged == nil {
		c.merged = l
		return nil
	}
	c.merged.state.merge(l.state)
	return nil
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
		if err := c.fold(l); err != nil {
			return Summary{}, err
		}
	}
	c.lanes = nil
	if c.merged == nil {
		c.merged = c.newLane()
	}
	state := c.merged.state
	if state.recorded > c.files {
		return Summary{}, fmt.Errorf("a count of at most %d files read %d", c.files, state.recorded)
	}

	frame := c.rules.frame(false)
	frame.EntriesRead = state.recorded
	frame.Total, frame.Direct = scope.Total, scope.Direct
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
		l.largest = topEx(l.largest, x, 4, bySize)
	}
	for i := range l.models {
		l.models[i].merge(&o.models[i])
	}
	if l.baseline != nil {
		l.baseline.merge(o.baseline)
	}
	l.overlap = l.overlap || o.overlap
}
