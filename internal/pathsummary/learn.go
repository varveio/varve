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

// countVersion names the way rules are learned and counted: the
// algorithm_version of a count's answer and of stored rules, which load
// only where it is this one. estimateVersion names an estimate from the
// same rules. Another name is due for any change to what a count makes of
// the same stored rules, since rules of the old name would load and count
// otherwise: a change to how the scan reads a name (a UUID inside a folder
// name), to how a rule reads a segment (the id reading of file and folder
// names, tokenReader.fit and folderPart), to claimOrder, or to the type or
// evidence of a field (a field of hex ids).
const (
	countVersion    = "sample-frozen-10"
	estimateVersion = "sample-estimate-3"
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
func Learn(ctx context.Context, s *Sampler, prefix string) (*Rules, error) {
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		return nil, fmt.Errorf("scope %q is not a folder", prefix)
	}
	return learn(ctx, s, prefix, true)
}

// learn learns the rules of the scope prefix from s, with the search for
// repeated folders on or off. An error is the context's, where it ends
// before the rules are learned, or the sample's.
func learn(ctx context.Context, s *Sampler, prefix string, folders bool) (*Rules, error) {
	reasons := map[string]bool{}
	items, eligible, charge, err := s.training(prefix, reasons)
	if err != nil {
		return nil, err
	}

	// The rows of file names are learned once and frozen: the baseline.
	leaves, leafDistinct, leafReasons, err := discoverRules(ctx, items, reasons, claimRounds)
	if err != nil {
		return nil, err
	}

	// The rows with repeated folders are the final rules: the sample is
	// counted against them again (claimSample), as a count would count it,
	// so that each row holds what a count gives it. A repeated-folder row
	// that holds a sample file that a row of file names beside it accepts
	// too is left out and the search made again without it, and where
	// that leaves another, the answer has no repeated folders: the sample
	// is in memory, so this reads nothing. The count is made whatever the
	// comparison budget of the searches left (folderWork): it is one
	// lookup of each sampled name, as the recount makes, and the rows it
	// leaves are the ones a count gives.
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
		few, overlaps, err := claimSample(ctx, items, with)
		if err != nil {
			return nil, err
		}
		if len(overlaps) == 0 {
			if with, err = settle(ctx, items, with, few); err != nil {
				return nil, err
			}
			r.models, r.reasons, r.distinct, r.baseline = with, found, n, leaves
			break
		}
		if excluded != nil {
			break
		}
		excluded = overlaps
	}
	// The search for repeated folders stops at the context's end; rules
	// it cut short are no answer.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r, nil
}

// claimRounds bounds the discoveries of the rows of file names that
// refuse groups of ids whose rows owned too few ids in a count of the
// sample (discoverRules).
const claimRounds = 3

// discoverRules discovers the rows of file names of the sample and their
// rules, with the limits they meet and how many candidates they had.
// The sample is then counted against the rules as a count would count it
// (claimSample): each name goes to the rule that claims it first, so that
// discovery and a count give a name one row. A group of ids whose rules
// then own too few ids is refused and the rows discovered again, at most
// rounds times. In the last, the paths of such groups are left out of
// their rows and the sample counted again until every rule of ids owns
// ids: their names go to the rows that claim them next, or to none. The
// rows hold the names the count gives them, and a row given none is left
// out.
func discoverRules(ctx context.Context, items sampleHeap, reasons map[string]bool, rounds int) ([]*model, int, map[string]bool, error) {
	refused := map[string]bool{}
	for round := 1; ; round++ {
		if err := ctx.Err(); err != nil {
			return nil, 0, nil, err
		}
		found := maps.Clone(reasons)
		models, distinct := discoverRefusing(items, found, refused)
		for _, m := range models {
			m.row.Rule = m.predicate()
		}
		widenSiblingFields(models)
		few, _, err := claimSample(ctx, items, models)
		if err != nil {
			return nil, 0, nil, err
		}
		if round >= rounds {
			models, err = settle(ctx, items, models, few)
			return models, distinct, found, err
		}
		if len(few) == 0 {
			return owning(models), distinct, found, nil
		}
		maps.Copy(refused, few)
	}
}

// settle leaves out of models, the rows the sample was counted against
// (claimSample), the paths of rules of ids that few says own too few ids,
// and counts the sample again, until every rule of ids owns ids: their
// names go to the rows that claim them next, or to none. Each count
// leaves out a path at least, so it counts the sample at most once for
// each path of models that ends in a group of ids. It returns the rows
// that hold names, or the context's error.
func settle(ctx context.Context, items sampleHeap, models []*model, few map[string]bool) ([]*model, error) {
	for len(few) > 0 {
		for _, m := range models {
			if m.folder == nil {
				m.leaveOut(few)
			}
		}
		models = slices.DeleteFunc(models, func(m *model) bool { return len(m.path) == 0 })
		var err error
		if few, _, err = claimSample(ctx, items, models); err != nil {
			return nil, err
		}
	}
	return owning(models), nil
}

// owning returns the models that hold names, or nil where none does.
func owning(models []*model) []*model {
	models = slices.DeleteFunc(models, func(m *model) bool { return len(m.items) == 0 })
	if len(models) == 0 {
		return nil
	}
	return models
}

// pathAt is path i of m's rule: its path, then its alternatives.
func (m *model) pathAt(i int) learnedPath {
	if i == 0 {
		return learnedPath{m.path, m.pinned}
	}
	return m.alternatives[i-1]
}

// groupKey names the group of ids that segment s of path i of m's rule
// (pathAt) ends: the path to it and the values of the captures above it
// that the walk pinned on that path, as the walk names it
// (sampleWalk.refused).
func (m *model) groupKey(i, s int) string {
	path := m.pathAt(i)
	n := 0
	for _, r := range path.rules[:s] {
		n += strings.Count(r.Shape, mark)
	}
	pins := make([]string, n)
	for c := range pins {
		if path.pinned&(1<<c) != 0 && c < len(m.row.Rule.Fixed) {
			pins[c] = m.row.Rule.Fixed[c]
		}
	}
	return groupKey(path.rules[:s+1], pins)
}

// leaveOut leaves out of m's rule the paths that begin with a group of
// ids that few holds (groupKey). Where it leaves out every path, m has no
// path and its rule is unchanged.
func (m *model) leaveOut(few map[string]bool) {
	var paths []learnedPath
	for i := range 1 + len(m.alternatives) {
		path := m.pathAt(i)
		left := true
		for s := range path.rules {
			left = left && !few[m.groupKey(i, s)]
		}
		if left {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		m.path, m.alternatives = nil, nil
		return
	}
	m.path, m.pinned = paths[0].rules, paths[0].pinned
	m.alternatives = nil
	if len(paths) > 1 {
		m.alternatives = paths[1:]
	}
	p := *m.row.Rule
	p.Segments, p.Alternatives = m.path, m.alternativeRules()
	m.row.Rule = &p
}

// claimSample counts the sample against models as a count does: a name
// that a repeated-folder row accepts goes to the first that does, and any
// other to the row of file names that claims it first (dirCache.lookup,
// in claimOrder). Each model holds the sampled names it is given, and
// each row of file names the row that a tally of them makes, its rule
// kept; a repeated-folder row holds its row, the tally of the same names.
// It returns the groups of ids, the paths that end in a rule of ids below
// the captures their rows pin (groupKey), whose ids, among the names the
// count gives their rows, are too few to be ids (idCount.ids), none
// included, and the repeated-folder rows, by folderKey, that hold a name
// a row of file names accepts too. It stops with the context's error
// where the context ends, which it checks every 1,024 names.
func claimSample(ctx context.Context, items sampleHeap, models []*model) (few, overlaps map[string]bool, err error) {
	owned := make([][]int32, len(models))
	tallies := make([]tally, len(models))
	var d dirCache
	d.order(models)
	ids := newIDEvidence(models, d.claims)
	overlaps = map[string]bool{}
	for i, it := range items {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
		}
		if o, _, _ := folderOwner(models, it.x.Key); o >= 0 {
			owned[o] = append(owned[o], int32(i))
			if r, _, _ := d.lookup(it.x.Key, models, nil); r != nil {
				overlaps[folderKey(models[o].folder)] = true
			}
			continue
		}
		r, leaf, _ := d.lookup(it.x.Key, models, nil)
		if r == nil {
			continue
		}
		owned[r.index] = append(owned[r.index], int32(i))
		first := r.observe(&tallies[r.index], leaf, it.measure())
		ids.add(r, leaf, first)
	}
	for i, m := range models {
		m.items = owned[i]
		if m.folder == nil && len(m.items) > 0 {
			rule := m.row.Rule
			m.row = renderRow(m.path, &tallies[i])
			m.row.Rule = rule
			m.guards = tallies[i].fields
		}
	}
	return ids.few(), overlaps, nil
}

// idEvidence is the ids that a count of the sample gives each group of
// ids (groupKey): the group that each segment of each claim's path ends
// in, "" where the segment's rule has no id capture, and the distinct
// values of each id capture of each group, none at first, so that a rule
// of ids that owns no name has too few.
type idEvidence struct {
	paths [][]string
	ids   map[string][]idCount
}

func newIDEvidence(models []*model, claims []claim) *idEvidence {
	e := &idEvidence{paths: make([][]string, len(claims)), ids: map[string][]idCount{}}
	for ci, c := range claims {
		for s, seg := range c.path {
			if !hasIDCapture(seg.Shape) {
				continue
			}
			if e.paths[ci] == nil {
				e.paths[ci] = make([]string, len(c.path))
			}
			key := models[c.index].groupKey(c.alternative, s)
			e.paths[ci][s] = key
			if e.ids[key] == nil {
				e.ids[key] = make([]idCount, strings.Count(seg.Shape, idMark))
			}
		}
	}
	return e
}

// add counts the ids of a name that row r takes, its file name leaf, and
// where it is the row's first in its directory (first) those of the
// row's folders.
func (e *idEvidence) add(r *directoryRow, leaf part, first bool) {
	for s, key := range e.paths[r.claim] {
		switch {
		case key == "":
		case s == len(r.parts):
			e.count(key, leaf)
		case first:
			e.count(key, r.parts[s])
		}
	}
}

// count counts the values of the id captures of p in group key.
func (e *idEvidence) count(key string, p part) {
	counts := e.ids[key]
	n := 0
	for k, c := range captures(p.shape) {
		if c.kind == idKind {
			counts[n].add(p.values[k])
			n++
		}
	}
}

// few is the groups whose ids are too few to be ids (idCount.ids).
func (e *idEvidence) few() map[string]bool {
	few := map[string]bool{}
	for key, counts := range e.ids {
		for _, c := range counts {
			if !c.ids() {
				few[key] = true
			}
		}
	}
	return few
}

// folderOwner is the index of the first repeated-folder row of models,
// which come before the rows of file names, that accepts key, with the
// member folder key is under and its relative path after the inner
// components (FolderRule.match), or -1. Discovery and a count give a name
// to a repeated-folder row so, before any row of file names.
func folderOwner(models []*model, key string) (int, string, string) {
	for i, m := range models {
		f := m.row.Rule.Folder
		if f == nil {
			break
		}
		if member, tail, ok := f.match(key); ok {
			return i, member, tail
		}
	}
	return -1, "", ""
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
// did not hold, and where the answer with repeated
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
