// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"errors"
	"hash/maphash"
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

const folderOverlap = "folder_overlap"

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
	directory         dirCache
	loose             tally
	reasons           map[string]bool
	descriptor        Measure
	recorded, unnamed int64
	descs             names
	child             string
	largest           []Example
	models            []tally

	// A recount with repeated-folder rows counts a second answer in the
	// same read: baseline, the rows of file names alone (baselineModels),
	// with its own rows, outside and folders, and nothing else of its own.
	// overlap reports a file that a repeated-folder row and a row of file
	// names beside it both accept.
	baseline       *laneState
	baselineModels []*model
	overlap        bool

	// matchedCap, where above 0, bounds matched to the lexicographically
	// smallest names it has met (a count on lanes, countedFolders); past
	// it matchedCapped is set and the other folders keep no routes. Once
	// left out a name never comes back, so those kept are whole. Once
	// matched is full, matchedLast is its largest name, found again after
	// each name it leaves out; refused says that child is one left out.
	matchedCap    int
	matchedCapped bool
	matchedLast   string
	refused       bool
}

func lane(rows int) *laneState {
	return &laneState{reasons: map[string]bool{}, descs: names{}, models: make([]tally, rows)}
}

// routesOf is the routes' files under the immediate folder child, or nil
// where child is no name that a folder is shown or named by.
func (l *laneState) routesOf(child string) *routeMeasures {
	if (l.routes != nil || l.refused) && child == l.child {
		return l.routes
	}
	if len(child) > TemplateKeyBytes || !utf8.ValidString(child) {
		return nil
	}
	routes := l.matched[child]
	if routes == nil {
		if !l.admit(child) {
			l.child, l.routes, l.refused = strings.Clone(child), nil, true
			return nil
		}
		routes = new(routeMeasures)
		l.matched[strings.Clone(child)] = routes
	}
	l.child, l.routes, l.refused = strings.Clone(child), routes, false
	return l.routes
}

// admit makes room in matched for a new name, or reports that the name is
// past those matched keeps (matchedCap).
func (l *laneState) admit(name string) bool {
	if l.matchedCap == 0 || len(l.matched) < l.matchedCap {
		return true
	}
	l.matchedCapped = true
	if l.matchedLast == "" {
		for k := range l.matched {
			l.matchedLast = max(l.matchedLast, k)
		}
	}
	if name >= l.matchedLast {
		return false
	}
	delete(l.matched, l.matchedLast)
	if l.child == l.matchedLast {
		l.child, l.routes = "", nil
	}
	l.matchedLast = ""
	return true
}

func (l *laneState) record(ctx context.Context, k string, m Measure, models []*model) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	x := m.example(k)
	why, ok := eligible(k, x.Size)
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
		winner.omitted = digest(k)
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
// first size is the space on disk (Summary.OnDisk). It samples every file
// in one pass, learns the scope's rules from the sample and recounts every
// file in a second pass, whose usage tally is the one measure of the scope,
// its folders and branches. folders turns the search for repeated folders on.
func compute(ctx context.Context, scan FilesystemScan, onDisk, folders bool) (Summary, error) {
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	first := newFingerprint()
	sample := NewSampler(InferenceSampleK)
	err := scan(nil, func(key string, size, length int64) error {
		m, err := fileMeasure(size, length)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		first.add(key, m)
		return sample.add(key, m)
	})
	if err := stopped(ctx, err, first.entries); err != nil {
		return Summary{}, err
	}
	rules, err := learn(ctx, sample, "", folders)
	if err != nil {
		return Summary{}, err
	}
	return rules.recount(ctx, scan, onDisk, &first, uint64(rules.eligible))
}

// fileMeasure is the Measure of one file of a scan, its size and length
// each nonnegative or UnknownLength.
func fileMeasure(size, length int64) (Measure, error) {
	if size < UnknownLength || length < UnknownLength {
		return Measure{}, errors.New("negative size")
	}
	m := Measure{Count: 1, Size: max(size, 0), Length: max(length, 0)}
	if size == UnknownLength {
		m.Unsized = 1
	}
	if length == UnknownLength {
		m.Unlengthed = 1
	}
	return m, nil
}

// stopped is the error of a pass that read entries and ended with err:
// a *Stopped where the context's own end stopped it, and a scan error of
// its own, such as an unreadable inventory, with its identity.
func stopped(ctx context.Context, err error, entries int64) error {
	if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
		return &Stopped{Entries: entries, Err: ctxErr}
	}
	return err
}

// fingerprint identifies the entries of one pass in any order, so that a
// recount can tell that its scan replayed the entries the first pass read.
type fingerprint struct {
	seeds   [2]maphash.Seed
	sum     [2]uint64
	entries int64
}

func newFingerprint() fingerprint {
	return fingerprint{seeds: [2]maphash.Seed{maphash.MakeSeed(), maphash.MakeSeed()}}
}

func (f *fingerprint) add(key string, m Measure) {
	x := m.example(key)
	record := struct {
		Key          string
		Size, Length int64
	}{key, x.Size, x.Length}
	for i, seed := range f.seeds {
		f.sum[i] += maphash.Comparable(seed, record)
	}
	f.entries++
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
func (r *Summary) immediateFolders(children []usage.Folder, state *laneState, reasons map[string]bool) map[string]*branchTally {
	folders := names{}
	branches := map[string]*branchTally{}
	var soleObject bool
	for _, child := range children {
		name := strings.TrimSuffix(child.Label, "/")
		if len(name) > TemplateKeyBytes || !utf8.ValidString(name) {
			continue
		}
		soleObject = soleObject || child.SoleObject()
		m := measured(child.Measure, r.OnDisk)
		r.FoldersCapped = folders.add(NamedMeasure{Name: name, Nearest: name, Kind: "folder", Measure: m}, folderCap) || r.FoldersCapped
		branch := &branchTally{total: m}
		routes := state.matched[name]
		if routes != nil {
			branch.matched = *routes
		}
		// A folder whose routes a capped count left out is no branch to
		// name: nothing says what its rows hold.
		if branch.notable(r.Total.Size) && (routes != nil || !state.matchedCapped) {
			branches[name] = branch
		}
	}
	r.Folders = folders.list(folderCap, "blended")
	r.FoldersCapped = r.FoldersCapped || state.matchedCapped

	// Direct counts the object of a folder that holds only the object at
	// its own key. Where folders are capped, a remainder that subtracts
	// direct and the folders shown would count it twice.
	if r.FoldersCapped && soleObject {
		reasons[folderOverlap] = true
	}
	return branches
}

func publishRows(r *Summary, state *laneState, branches map[string]*branchTally, models []*model, reasons map[string]bool) error {
	order := rankRows(models, r.Total)
	var indexes, dropped []int
	seen := map[string]bool{}
	for _, i := range order {
		title := models[i].row.Template
		if seen[title] {
			reasons["ambiguous_title"] = true
			dropped = append(dropped, i)
		} else {
			seen[title] = true
			indexes = append(indexes, i)
		}
	}
	if len(dropped) > 0 {
		// Rank the rows left again: one left out before the last slots
		// by files moves their boundary with the slots by share. The
		// rows are published in that order, those left out last.
		kept := make([]*model, len(indexes))
		for j, i := range indexes {
			kept[j] = models[i]
		}
		previous := indexes
		indexes = make([]int, len(previous))
		for j, k := range rankRows(kept, r.Total) {
			indexes[j] = previous[k]
		}
		order = slices.Concat(indexes, dropped)
	}
	candidates := make([]Row, len(indexes))
	for j, i := range indexes {
		candidates[j] = models[i].row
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
			r.FolderLayouts[f.Name] = saved > 0 && saved >= f.Measure.Count/2+f.Measure.Count%2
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
