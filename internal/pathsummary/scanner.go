// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"crypto/sha256"
	"errors"
	"hash/maphash"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/usage"
)

// NamedMeasure gives an immediate folder or descriptor an exact measure and an example location.
type NamedMeasure struct {
	Name    string  `json:"name"`
	Nearest string  `json:"nearest"`
	Kind    string  `json:"kind"`
	Measure Measure `json:"measure"`
}

const folderCap = 32

type names map[string]*NamedMeasure

// Keep the lexicographically smallest names. Once evicted, a name cannot
// re-enter, so retained names have exact totals after parallel union.
func (v names) add(x NamedMeasure, limit int) bool {
	capped := false
	if prev, ok := v[x.Name]; ok {
		addM(&prev.Measure, x.Measure)
		if x.Nearest != "" && x.Nearest != prev.Nearest && (prev.Nearest == "" || byDepth(Example{Key: x.Nearest}, Example{Key: prev.Nearest}) < 0) {
			prev.Nearest = strings.Clone(x.Nearest)
		}
		return false
	}
	if len(v) == limit {
		capped = true
		last := ""
		for k := range v {
			if k > last {
				last = k
			}
		}
		if x.Name >= last {
			return true
		}
		delete(v, last)
	}
	x.Name = strings.Clone(x.Name)
	x.Nearest = strings.Clone(x.Nearest)
	v[x.Name] = &x
	return capped
}

func (v names) list(limit int, rank string) []NamedMeasure {
	a := make([]NamedMeasure, 0, len(v))
	for _, x := range v {
		a = append(a, *x)
	}
	sort.Slice(a, func(i, j int) bool { return rankedBefore(a[i].Measure, a[j].Measure, a[i].Name, a[j].Name, rank) })
	return a[:min(limit, len(a))]
}

// laneState is one pass's read. In the recount, matched holds the files
// each route matched under each immediate folder that has a name to show,
// and routes those of the folder child, the last one read.
type laneState struct {
	matched           map[string]*routeMeasures
	routes            *routeMeasures
	hashBuffer        [TemplateKeyBytes]byte
	eligibleCount     int64
	directory         dirCache
	loose             tally
	reasons           map[string]bool
	descriptor        Measure
	recorded, unnamed int64
	descs             names
	child             string
	largest           []Example
	seed              [2]maphash.Seed
	fingerprint       [2]uint64
	models            []tally

	// A recount with repeated-folder rows counts a second answer in the
	// same read: baseline, the rows of file names alone (baselineModels),
	// with its own rows, outside and folders, and nothing else of its own.
	// overlap reports a file that a repeated-folder row and a row of file
	// names beside it both accept.
	baseline       *laneState
	baselineModels []*model
	overlap        bool
}

func lane(rows int) *laneState {
	return &laneState{reasons: map[string]bool{}, descs: names{}, models: make([]tally, rows)}
}

// routesOf is the routes' files under the immediate folder child, or nil
// where child is no name that a folder is shown or named by.
func (l *laneState) routesOf(child string) *routeMeasures {
	if l.routes != nil && child == l.child {
		return l.routes
	}
	if len(child) > TemplateKeyBytes || !utf8.ValidString(child) {
		return nil
	}
	l.child = strings.Clone(child)
	l.routes = l.matched[l.child]
	if l.routes == nil {
		l.routes = new(routeMeasures)
		l.matched[l.child] = l.routes
	}
	return l.routes
}

// Hash borrowed or oversized strings without allocating a byte slice per key.
func (l *laneState) digest(key string) [32]byte {
	if len(key) <= len(l.hashBuffer) {
		n := copy(l.hashBuffer[:], key)
		return sha256.Sum256(l.hashBuffer[:n])
	}
	h := sha256.New()
	for len(key) > 0 {
		n := copy(l.hashBuffer[:], key)
		h.Write(l.hashBuffer[:n])
		key = key[n:]
	}
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

func (l *laneState) record(ctx context.Context, k string, m Measure, sample *sampleSet, models []*model) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	n := m.Size
	if m.Partial() {
		n = -1
	}

	why, ok := eligible(k, n)
	length := m.Length
	if m.Unlengthed > 0 {
		length = -1
	}
	x := Example{Key: k, Size: n, Length: length}
	record := struct {
		Key          string
		Size, Length int64
	}{k, n, length}
	for i, seed := range l.seed {
		l.fingerprint[i] += maphash.Comparable(seed, record)
	}

	if sample != nil {
		if ok {
			l.eligibleCount++
			sample.add(sampleItem{x: x, hash: l.digest(k), measure: m})
		}
		return nil
	}

	child, _, hasChild := strings.Cut(k, "/")

	l.sidebars(why, x, m)
	l.count(k, why, ok, x, m, models, child, hasChild)
	if l.baseline != nil {
		l.baseline.count(k, why, ok, x, m, l.baselineModels, child, hasChild)
	}
	return nil
}

// count counts a file of the recount in the row of models that accepts
// it, a repeated-folder row before a row of file names, or outside the
// rows.
func (l *laneState) count(k, why string, ok bool, x Example, m Measure, models []*model, child string, hasChild bool) {
	if !ok && why == "unnamed" {
		l.unnamed++
		addM(&l.loose.m, m)
		return
	}
	// The files a route matched under a folder are kept from its first
	// match there, so a folder that no row matches in keeps nothing.
	routes := func() *routeMeasures {
		if !hasChild {
			return nil
		}
		return l.routesOf(child)
	}
	if ok && l.recordFolder(k, x, m, models, routes) {
		return
	}
	if ok && l.directory.record(k, x, m, models, l.models, l.reasons, routes) {
		return
	}
	if why != "" && why != "literal" {
		l.reasons[why] = true
	}
	addM(&l.loose.m, m)
	if len(k) <= TemplateKeyBytes {
		l.loose.bag.add(x)
	}
}

// recordFolder counts a file in the repeated-folder row that accepts it;
// no two of them accept one file. Where a row of file names beside them
// accepts it too, two rows of the answer would accept one file: overlap
// says so, and the answer is the baseline (compute).
func (l *laneState) recordFolder(k string, x Example, m Measure, models []*model, routes func() *routeMeasures) bool {
	for i, model := range models {
		f := model.row.Rule.Folder
		if f == nil {
			// The repeated-folder rows come first.
			return false
		}
		member, tail, ok := f.match(k)
		if !ok {
			continue
		}
		if r, _, _ := l.directory.lookup(k, models, l.models); r != nil {
			l.overlap = true
		}
		l.models[i].addFolder(f, k, member, tail, x, m, l.directory.scopeNames)
		if under := routes(); under != nil {
			under.add(i, m)
		}
		return true
	}
	return false
}

func (l *laneState) sidebars(why string, x Example, m Measure) {
	k := x.Key
	winner := x
	if len(k) > TemplateKeyBytes || why == "unnamed" {
		winner.Key = ""
		winner.omitted = l.digest(k)
	}
	l.largest = topEx(l.largest, winner, 4, bySize)

	if why != "unnamed" {
		nearest := winner.Key
		if isDesc(k) {
			addM(&l.descriptor, m)
			base := k[strings.LastIndexByte(k, '/')+1:]
			if len(base) <= TemplateKeyBytes {
				if nearest == "" {
					base = strings.Clone(base)
				}
				l.descs.add(NamedMeasure{Name: base, Nearest: nearest, Kind: "descriptor", Measure: m}, DescriptorCap)
			}
		}
	}
}

// Stopped is a Compute that its context ended before the summary was made.
// Entries is the number of distinct entries it had read by then; Err is the
// context's error.
type Stopped struct {
	Entries int64
	Err     error
}

func (s *Stopped) Error() string {
	return s.Err.Error()
}

func (s *Stopped) Unwrap() error {
	return s.Err
}

// FilesystemScan replays a Filesystem's listing in a single lane: each file's
// key, its space on disk and its length. A tally that is not nil counts
// every entry the scan reads, keyed relative to the scope.
type FilesystemScan func(tally *usage.Tally, emit func(key string, allocated, length int64) error) error

// ComputeFilesystem is Compute for a Filesystem's listing, whose sizes are
// space on disk: every figure, and every choice that compares sizes, is of
// the allocated bytes, and each Measure carries the lengths beside them.
// Scan must replay the same triples on each invocation, each size
// nonnegative or UnknownLength.
func ComputeFilesystem(ctx context.Context, scan FilesystemScan) (Summary, error) {
	if scan == nil {
		return Summary{}, errors.New("missing inventory scan")
	}
	return compute(ctx, scan, true, true)
}

// Compute learns recurring layouts and recounts their coverage in a pinned inventory.
// Scan must replay the same key and size pairs on each invocation, each size
// nonnegative or UnknownLength, and propagate callback errors. When ctx ends
// first and the scan returns its error, the error is a *Stopped.
func Compute(ctx context.Context, scan Scan) (Summary, error) {
	return computeBucket(ctx, scan, true)
}

// computeBucket is Compute, with the search for repeated folders on or off.
func computeBucket(ctx context.Context, scan Scan, folders bool) (Summary, error) {
	if scan == nil {
		return Summary{}, errors.New("missing inventory scan")
	}
	return compute(ctx, func(tally *usage.Tally, emit func(string, int64, int64) error) error {
		return scan(func(key string, size int64) error {
			if tally != nil {
				if err := tally.AddObject([]byte(key), size); err != nil {
					return err
				}
			}
			return emit(key, size, 0)
		})
	}, false, folders)
}

// compute decides by the first size of each file and carries the second,
// which a Bucket's scan gives as 0. onDisk marks a Filesystem's scan, whose
// first size is the space on disk (Summary.OnDisk). The recount feeds the
// usage tally, the one measure of the scope, its folders and branches.
// folders turns the search for repeated folders on.
func compute(ctx context.Context, scan FilesystemScan, onDisk, folders bool) (Summary, error) {
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	seeds := [2]maphash.Seed{maphash.MakeSeed(), maphash.MakeSeed()}
	// The recount reads the entries of the first pass again, so the
	// distinct entries read are the most that one pass has read.
	var entriesRead int64
	read := func(sample *sampleSet, models, baseline []*model, scopeNames uint64, tally *usage.Tally) (*laneState, error) {
		state := lane(len(models))
		if sample == nil {
			state.matched = map[string]*routeMeasures{}
			if baseline != nil {
				state.baseline, state.baselineModels = lane(len(baseline)), baseline
				state.baseline.matched = map[string]*routeMeasures{}
				state.baseline.directory.scopeNames = scopeNames
			}
		}
		state.seed = seeds
		state.directory.scopeNames = scopeNames
		var entries int64
		err := scan(tally, func(key string, size, length int64) error {
			if size < UnknownLength || length < UnknownLength {
				return errors.New("negative size")
			}
			m := Measure{Count: 1, Size: max(size, 0), Length: max(length, 0)}
			if size == UnknownLength {
				m.Unsized = 1
			}
			if length == UnknownLength {
				m.Unlengthed = 1
			}
			if err := state.record(ctx, key, m, sample, models); err != nil {
				return err
			}
			entries++
			return nil
		})
		entriesRead = max(entriesRead, entries)
		state.recorded = entries
		// Only the context's own end is a *Stopped; a scan error of its own,
		// such as an unreadable inventory, keeps its identity.
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return nil, &Stopped{Entries: entriesRead, Err: ctxErr}
		}
		if err != nil {
			return nil, err
		}
		state.directory.flush(models, state.models)
		if state.baseline != nil {
			state.baseline.directory.flush(baseline, state.baseline.models)
		}
		return state, nil
	}

	var sample sampleSet
	first, err := read(&sample, nil, nil, 0, nil)
	if err != nil {
		return Summary{}, err
	}

	items, charge := sample.trainingSet(first.eligibleCount, first.reasons)

	// The rows of file names are learned once and frozen: the baseline.
	leafReasons := maps.Clone(first.reasons)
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
	models, reasons, distinct := leaves, leafReasons, leafDistinct
	var baseline []*model
	work := &folderWork{ctx: ctx}
	var excluded map[string]bool
	for folders {
		found := maps.Clone(leafReasons)
		with, n := withFolders(work, items, leaves, leafDistinct, found, excluded)
		if len(with) == 0 || with[0].folder == nil {
			models, reasons, distinct = with, found, n
			break
		}
		with = frozen(with)
		overlaps := sampleOverlaps(work, items, with)
		if len(overlaps) == 0 {
			models, reasons, distinct, baseline = with, found, n, leaves
			break
		}
		if excluded != nil {
			break
		}
		excluded = overlaps
	}

	// The recount is the one other read. With repeated-folder rows it
	// counts two answers, theirs and the baseline's, which share the
	// read, the usage tally and the largest files and descriptors.
	tally := usage.NewTally()
	state, err := read(nil, models, baseline, uint64(first.eligibleCount), tally)
	if err != nil {
		return Summary{}, err
	}
	if first.recorded != state.recorded || first.fingerprint != state.fingerprint {
		return Summary{}, errors.New("scan source changed between passes")
	}

	figures := tally.Result()
	finish := func(state *laneState, models []*model, reasons map[string]bool, distinct int) (Summary, error) {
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

		r := Summary{EntriesRead: entriesRead, Scope: "subtree", Version: "sample-frozen-8", Top: []Row{}, Distinct: distinct, OnDisk: onDisk}
		direct := figures.Direct
		if !onDisk {
			direct = usage.BucketDirect(direct, figures.Children)
		}
		r.Total, r.Direct, r.Others = measured(figures.Total, onDisk), measured(direct, onDisk), measured(figures.NonFiles, onDisk)
		branches := r.immediateFolders(figures.Children, state.matched)
		r.Inference = Inference{Method: "sample_frozen_recount", SampleSize: ptr(int64(len(items)))}
		r.sampleBytes = charge
		if err := publishRows(&r, state, branches, models, reasons); err != nil {
			return Summary{}, err
		}
		return r, nil
	}
	if baseline == nil {
		return finish(state, models, reasons, distinct)
	}

	// The answer is the baseline where the recount found a file in two
	// rows, one the sample did not hold or that went unchecked, and where
	// the answer with repeated folders abstains and the baseline does
	// not: repeated folders never turn an answer into an abstention.
	base := state.baseline
	base.descriptor, base.descs, base.largest = state.descriptor, state.descs, state.largest
	if state.overlap {
		return finish(base, baseline, leafReasons, leafDistinct)
	}
	answer, err := finish(state, models, reasons, distinct)
	if err != nil || !answer.Abstain {
		return answer, err
	}
	// The baseline is only wanted here for an answer that shows; where it
	// has none to give, an error of its own included, the answer with
	// repeated folders stands.
	if without, err := finish(base, baseline, leafReasons, leafDistinct); err == nil && !without.Abstain {
		return without, nil
	}
	return answer, nil
}

// frozen returns models for a recount beside the baseline's: each row of
// file names a copy with its own predicate, so that what one answer
// makes of a row after the recount leaves the other's as it was.
func frozen(models []*model) []*model {
	out := make([]*model, len(models))
	for i, m := range models {
		if m.folder != nil {
			m.row.Rule = m.predicate()
			out[i] = m
			continue
		}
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

// immediateFolders sets the folders of the usage tally's children that
// have a name to show, the first folderCap names, and returns those that
// hold a twentieth of the scope's bytes or more, wherever their names
// sort, each with the files that each route matched under it.
func (r *Summary) immediateFolders(children []usage.Folder, matched map[string]*routeMeasures) map[string]*branchTally {
	folders := names{}
	branches := map[string]*branchTally{}
	for _, child := range children {
		name := strings.TrimSuffix(child.Label, "/")
		if len(name) > TemplateKeyBytes || !utf8.ValidString(name) {
			continue
		}
		m := measured(child.Measure, r.OnDisk)
		r.FoldersCapped = folders.add(NamedMeasure{Name: name, Nearest: name, Kind: "folder", Measure: m}, folderCap) || r.FoldersCapped
		branch := &branchTally{total: m}
		if routes := matched[name]; routes != nil {
			branch.matched = *routes
		}
		if branch.notable(r.Total.Size) {
			branches[name] = branch
		}
	}
	r.Folders = folders.list(folderCap, "blended")
	return branches
}

func publishRows(r *Summary, state *laneState, branches map[string]*branchTally, models []*model, reasons map[string]bool) error {
	order := rankRows(models, r.Total)
	var candidates []Row
	var indexes []int
	seen := map[string]bool{}
	for _, i := range order {
		title := models[i].row.Template
		if seen[title] {
			reasons["ambiguous_title"] = true
		} else {
			seen[title] = true
			candidates = append(candidates, models[i].row)
			indexes = append(indexes, i)
		}
	}
	groups := TableGroups(candidates)
	if len(groups) > TemplateMaxRows {
		reasons["model_limit"] = true
	}
	keep := make([]bool, len(models))
	selected := selectGroups(groups, candidates, indexes, branches, r.Total)
	for _, group := range selected {
		for _, j := range group {
			keep[indexes[j]] = true
		}
	}

	candidate := make([]bool, len(models))
	for _, i := range indexes {
		candidate[i] = true
	}

	var covered Measure
	var shown []int
	for _, i := range order {
		m := models[i]
		if m.row.Measure.bad {
			return errors.New("row measure overflow")
		}
		if !keep[i] {
			r.hidden = append(r.hidden, m.row.Rule)
			addM(&state.loose.m, m.group.m)
			state.loose.bag.merge(m.group.bag)
			if candidate[i] {
				r.Omitted = append(r.Omitted, m.row)
			}
			continue
		}
		shown = append(shown, i)
		r.Top = append(r.Top, m.row)
		addM(&covered, m.row.Measure)
	}
	if state.loose.m.bad {
		return errors.New("outside measure overflow")
	}
	numberGroups(r.Top)
	finishSummary(r, state, covered, reasons)
	displayed := shown
	if r.Abstain {
		displayed = nil
		if i := r.StandaloneFamily(); i >= 0 {
			displayed = shown[i : i+1]
		}
	}
	r.UncoveredBranches = branchHints(r.Total, branches, displayed, r.OnDisk)
	if r.Abstain {
		r.FolderLayouts = map[string]bool{}
		for _, f := range r.Folders {
			var saved int64
			if routes := state.matched[f.Name]; routes != nil {
				for _, i := range shown {
					row := models[i].row
					switch {
					case row.instance == 0:
						saved += max(0, routes.of(i).Count-1)
					case row.Rule.Folder.Parent != "":
						// A repeated folder below the scope is in one folder of it.
						saved += max(0, routes.of(i).Count-row.instance)
					}
				}
			}
			r.FolderLayouts[f.Name] = saved >= f.Measure.Count/2+f.Measure.Count%2
		}
	}
	return nil
}

// abstains reports whether rows that cover covered and repeat repeated
// (repeats) leave the scope unsummed: they repeat fewer than half of its
// files, or cover less than a quarter of its known bytes.
func abstains(total, covered Measure, repeated int64) bool {
	return total.Count == 0 || repeated < total.Count/2+total.Count%2 ||
		!total.Sizeless() && !covered.Sizeless() && covered.Size < total.Size/4+min(total.Size%4, 1)
}

func finishSummary(r *Summary, state *laneState, covered Measure, reasons map[string]bool) {
	r.Matched = covered
	r.Loose = LooseSummary{state.loose.m, state.unnamed, state.loose.bag.list()}

	// Each name has one owner. Filesystem identities can have names in
	// several rows or in both a row and the remainder.
	unassigned := r.Total.Count - r.Loose.Measure.Count
	for _, row := range r.Top {
		if row.Measure.Count > unassigned {
			r.SharedIdentities = true
			break
		}
		unassigned -= row.Measure.Count
	}

	r.Descriptors = state.descriptor
	r.DescriptorFiles = state.descs.list(8, "name")
	r.Largest = append([]Example{}, state.largest...)
	if r.Total.Count > 0 {
		r.Covered.Count = float64(covered.Count) / float64(r.Total.Count)
	}
	if r.Total.Size > 0 {
		r.Covered.Size = float64(covered.Size) / float64(r.Total.Size)
	}
	r.Covered.unknown = r.Total.Partial()
	var repeated int64
	for _, row := range r.Top {
		repeated += repeats(row)
	}
	r.Abstain = abstains(r.Total, covered, repeated)
	r.Inference.Reasons = []string{}
	for why := range reasons {
		r.Inference.Reasons = append(r.Inference.Reasons, why)
	}
	slices.Sort(r.Inference.Reasons)
	r.Inference.Capped = len(reasons) > 0
}

// measured is a figure of the usage tally as the summary decides by: on
// a Filesystem the space on disk, with the length beside it, and on a
// Bucket the length.
func measured(m usage.Measure, onDisk bool) Measure {
	if !onDisk {
		return Measure{Count: m.Objects, Size: m.Bytes, Unsized: m.Unsized}
	}
	a := m.Allocation
	return Measure{Count: m.Objects, Size: a.Bytes, Unsized: a.Missing, Entries: a.Known + a.Missing, Length: m.Bytes, Unlengthed: m.Unsized}
}
