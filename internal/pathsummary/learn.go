// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/usage"
)

const (
	countVersion    = "sample-frozen-9"
	estimateVersion = "sample-estimate-2"
)

// Rules are the frozen layouts learned for one scope from a sample
// (Learn): the rows that are counted, and where they include repeated
// folders the rows of file names alone beside them. They hold none of the
// Sampler's state, and counting does not change them.
type Rules struct {
	prefix string

	// models are the rows counted; baseline, where not nil, are the rows
	// of file names alone, counted beside them as a second answer.
	models, baseline []*model

	// reasons and distinct are the limits and candidates of models, and
	// leafReasons and leafDistinct those of baseline.
	reasons, leafReasons   map[string]bool
	distinct, leafDistinct int

	// sampled is the names learned from, eligible the eligible names of the
	// scope they stand for, and sampleBytes what learning may have held.
	sampled, eligible int64
	sampleBytes       int

	// sampler and version name the Sampler the rules were learned from and
	// its state then; sampler is 0 where they were not learned here.
	sampler, version uint64
}

// Learn learns the layouts of the scope prefix from s, which must hold only
// keys that begin with prefix, as a registered path's Sampler does once
// the Samplers of the registered paths below it are merged into it. The
// prefix is a folder, ending in a slash, or empty for the root. An error
// is the context's, a prefix that is no folder or a key outside the scope.
// For an estimate, some uniform names are reserved for measurement.
func Learn(ctx context.Context, s *Sampler, prefix string) (*Rules, error) {
	s = s.forPrefix(prefix)
	if !s.complete() && s.eligible.Count > int64(len(s.uniform)) {
		training, test := s.split()
		if len(test) != 0 {
			view := *s
			view.uniform = training
			s = &view
		}
	}
	return learnScope(ctx, s, prefix)
}

// LearnForCount uses the full discovery budget for a subsequent exact
// count. Its rules cannot estimate shares from the same sample.
func LearnForCount(ctx context.Context, s *Sampler, prefix string) (*Rules, error) {
	r, err := learnScope(ctx, s, prefix)
	if err == nil {
		r.sampler = 0
	}
	return r, err
}

func learnScope(ctx context.Context, s *Sampler, prefix string) (*Rules, error) {
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		return nil, fmt.Errorf("scope %q is not a folder", prefix)
	}
	r, err := learn(ctx, s, prefix, true)
	if err != nil {
		return nil, err
	}
	// The search for repeated folders stops at the context's end; rules
	// it cut short are no answer.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r, nil
}

// learn learns the rules of the scope prefix from s, with the search for
// repeated folders on or off.
func learn(ctx context.Context, s *Sampler, prefix string, folders bool) (*Rules, error) {
	reasons := map[string]bool{}
	items, eligible, charge, err := s.training(prefix, reasons)
	if err != nil {
		return nil, err
	}

	// The rows of file names are learned once and frozen: the baseline.
	leafReasons := maps.Clone(reasons)
	leaves, leafDistinct := discoverSample(items, leafReasons)
	for _, m := range leaves {
		m.row.Rule = m.predicate()
	}

	widenSiblingFields(leaves)

	// A repeated-folder row that
	// holds a sample file that a row of file names beside it accepts too
	// is left out and the search made again without it, and where that
	// leaves another, the answer has no repeated folders: the sample is
	// in memory, so this reads nothing. The searches and the checks share
	// the comparison budget of one request (folderWork); a check that the
	// budget left does not cover is left to the recount.
	r := &Rules{
		prefix:       prefix,
		models:       leaves,
		reasons:      leafReasons,
		distinct:     leafDistinct,
		leafReasons:  leafReasons,
		leafDistinct: leafDistinct,
		sampled:      int64(len(items)),
		eligible:     eligible,
		sampleBytes:  charge,
		sampler:      s.id,
		version:      s.version,
	}
	work := &folderWork{ctx: ctx}
	var excluded map[string]bool
	for folders {
		found := maps.Clone(leafReasons)
		with, n := withFolders(work, items, leaves, leafDistinct, found, excluded)
		if len(with) == 0 || with[0].folder == nil {
			r.models, r.reasons, r.distinct = with, found, n
			break
		}
		with = frozen(with)
		overlaps := sampleOverlaps(work, items, with)
		if len(overlaps) == 0 {
			r.models, r.reasons, r.distinct, r.baseline = with, found, n, leaves
			break
		}
		if excluded != nil {
			break
		}
		excluded = overlaps
	}
	return r, nil
}

// fresh returns copies of the rules' models and baseline for one count,
// which renders, merges and renumbers its own.
func (r *Rules) fresh() (models, baseline []*model) {
	return cloneModels(r.models), cloneModels(r.baseline)
}

// leaves returns copies of the rows of file names alone, with their
// limits and candidates: the baseline, which may have none, where there
// are repeated-folder rows, and otherwise the rows themselves.
func (r *Rules) leaves() ([]*model, map[string]bool, int) {
	if slices.ContainsFunc(r.models, func(m *model) bool { return m.folder != nil }) {
		return cloneModels(r.baseline), maps.Clone(r.leafReasons), r.leafDistinct
	}
	return cloneModels(r.models), maps.Clone(r.reasons), r.distinct
}

func cloneModels(models []*model) []*model {
	if models == nil {
		return nil
	}
	out := make([]*model, len(models))
	for i, m := range models {
		c := *m
		p := *m.row.Rule
		p.Fixed = slices.Clone(p.Fixed)
		p.Alternatives = slices.Clone(p.Alternatives)
		c.row.Rule = &p
		c.alternatives = slices.Clone(m.alternatives)
		out[i] = &c
	}
	return out
}

// count reads scan through one lane that counts every file against models
// and, where baseline is not nil, against it beside them. first, where not
// nil, is the first pass's fingerprint, which the read must match.
func (r *Rules) count(ctx context.Context, scan FilesystemScan, tally *usage.Tally, models, baseline []*model, first *fingerprint, bound uint64) (*laneState, error) {
	state := lane(len(models))
	state.matched = map[string]*routeMeasures{}
	state.directory.scopeNames = bound
	if baseline != nil {
		state.baseline, state.baselineModels = lane(len(baseline)), baseline
		state.baseline.matched = map[string]*routeMeasures{}
		state.baseline.directory.scopeNames = bound
	}
	read := fingerprint{}
	if first != nil {
		read.seeds = first.seeds
	}
	err := scan(tally, func(key string, size, length int64) error {
		m, err := fileMeasure(size, length)
		if err != nil {
			return err
		}
		if err := state.record(ctx, key, m, models); err != nil {
			return err
		}
		if first != nil {
			read.add(key, m)
		} else {
			read.entries++
		}
		return nil
	})
	entries := read.entries
	if first != nil {
		// The recount reads the entries of the first pass again, so the
		// distinct entries read are the most that one pass has read.
		entries = max(entries, first.entries)
	}
	if err := stopped(ctx, err, entries); err != nil {
		return nil, err
	}
	if first != nil && (first.entries != read.entries || first.sum != read.sum) {
		return nil, errors.New("scan source changed between passes")
	}
	state.recorded = entries
	state.directory.flush(models, state.models)
	if state.baseline != nil {
		state.baseline.directory.flush(baseline, state.baseline.models)
	}
	return state, nil
}

// recount counts every file that scan replays against the rules: the
// exact pass. With repeated-folder rows it counts two answers, theirs and
// the baseline's, which share the read, the usage tally and the largest
// files and descriptors.
func (r *Rules) recount(ctx context.Context, scan FilesystemScan, onDisk bool, first *fingerprint, bound uint64) (Summary, error) {
	models, baseline := r.fresh()
	tally := usage.NewTally()
	state, err := r.count(ctx, scan, tally, models, baseline, first, bound)
	if err != nil {
		return Summary{}, err
	}
	figures := tally.Result()
	if tally.FoldersOverlap() {
		state.reasons[folderOverlap] = true
		if state.baseline != nil {
			state.baseline.reasons[folderOverlap] = true
		}
	}
	frame := r.frame(onDisk)
	frame.EntriesRead = state.recorded
	direct := figures.Direct
	if !onDisk {
		direct = usage.BucketDirect(direct, figures.Children)
	}
	frame.Total, frame.Direct, frame.Others = measured(figures.Total, onDisk), measured(direct, onDisk), measured(figures.NonFiles, onDisk)
	return r.answer(frame, figures.Children, state, models, baseline)
}

// frame is a summary of the rules before any row: how they were learned.
func (r *Rules) frame(onDisk bool) Summary {
	return Summary{
		Scope:       "subtree",
		Version:     countVersion,
		Top:         []Row{},
		OnDisk:      onDisk,
		Inference:   Inference{Method: "sample_frozen_recount", SampleSize: ptr(r.sampled)},
		sampleBytes: r.sampleBytes,
	}
}

// answer finishes the count in state as the summary frame begins it.
// Where it counted repeated-folder rows beside the baseline, the answer is
// the baseline where the count found a file in two rows, one the sample
// did not hold or that went unchecked, and where the answer with repeated
// folders abstains and the baseline does not: repeated folders never turn
// an answer into an abstention.
func (r *Rules) answer(frame Summary, children []usage.Folder, state *laneState, models, baseline []*model) (Summary, error) {
	if baseline == nil {
		return finish(frame, children, state, models, maps.Clone(r.reasons), r.distinct)
	}
	base := state.baseline
	base.descriptor, base.descs, base.largest = state.descriptor, state.descs, state.largest
	if state.overlap {
		return finish(frame, children, base, baseline, maps.Clone(r.leafReasons), r.leafDistinct)
	}
	answer, err := finish(frame, children, state, models, maps.Clone(r.reasons), r.distinct)
	if err != nil || !answer.Abstain {
		return answer, err
	}
	// The baseline is only wanted here for an answer that shows; where it
	// has none to give, an error of its own included, the answer with
	// repeated folders stands.
	if without, err := finish(frame, children, base, baseline, maps.Clone(r.leafReasons), r.leafDistinct); err == nil && !without.Abstain {
		return without, nil
	}
	return answer, nil
}

// finish publishes the rows that state counted on r, a summary frame
// whose totals are set, with children the scope's immediate folders.
func finish(r Summary, children []usage.Folder, state *laneState, models []*model, reasons map[string]bool, distinct int) (Summary, error) {
	for why := range state.reasons {
		reasons[why] = true
	}

	// A rule whose files more specific rules all claimed has no row.
	kept := make([]*model, 0, len(models))
	to := make([]int, len(models))
	for i, m := range models {
		if state.models[i].m.Count == 0 {
			continue
		}
		to[i] = len(kept)
		kept = append(kept, m)
		m.group = state.models[i]
		pred := m.row.Rule
		m.row = renderRow(m.path, &m.group)
		m.row.Rule = pred
		if m.folder != nil {
			m.row.instance = m.group.largestMember()
		}
	}
	if len(kept) < len(models) {
		for _, routes := range state.matched {
			routes.renumber(to)
		}
	}
	models = kept

	models = mergeRecountTitles(models, state.matched)

	r.Distinct = distinct
	branches := r.immediateFolders(children, state, reasons)
	if err := publishRows(&r, state, branches, models, reasons); err != nil {
		return Summary{}, err
	}
	return r, nil
}
