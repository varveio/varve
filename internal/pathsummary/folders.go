// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"slices"
	"strings"
	"sync"
)

// Repeated folders are sibling folders whose subtrees repeat one another,
// whatever their names: sample folders of a pipeline, each with the same
// report inside. Rows of file names describe them one file name at a time,
// which no 15 groups can sum up when a folder repeats many names; a
// repeated-folder row describes the folder once, its relative paths as its
// last field.
const (
	// folderSiblingLimit bounds the sibling folders compared at one folder
	// of the sample, the largest first.
	folderSiblingLimit = 512
	// folderWorkLimit is the comparison budget of one request: it bounds
	// the relative paths read and compared for siblings, in admission and
	// in the check of the sample's overlaps. Past it, no other repeated
	// folder is looked for. Walking the sample's folders is not charged;
	// the sample, the depth and the key length bound it.
	folderWorkLimit = 1 << 22
	// folderLeafGroups is the number of rows of file names that may sum a
	// repeated folder up before a repeated-folder row replaces them.
	folderLeafGroups = 4
	// folderModelLimit bounds the repeated-folder candidates, the ones that
	// hold the most first, so that rows of file names keep the rest of the
	// FrozenRouteLimit.
	folderModelLimit = 12
)

// ownName stands for a member folder's own name inside a relative shape.
const ownName = "\x01"

// FolderRule is the frozen predicate of a repeated-folder row. It accepts a
// file whose path is Parent, then one of Names, then a remainder whose
// relative shape (tailShape) is one of Tails. Each tail begins with the
// components of Inner, ownName standing for the member's own name, so a
// template can show them. Key is the key that every name spells as
// Key=value, which the template keeps.
type FolderRule struct {
	Parent string   `json:"parent"`
	Key    string   `json:"key,omitempty"`
	Names  []string `json:"names"`
	Inner  []string `json:"inner"`
	Tails  []string `json:"tails"`

	once  sync.Once
	names map[string]bool
	tails map[string]bool
}

func (f *FolderRule) index() {
	f.names = make(map[string]bool, len(f.Names))
	for _, name := range f.Names {
		f.names[name] = true
	}
	f.tails = make(map[string]bool, len(f.Tails))
	for _, tail := range f.Tails {
		f.tails[tail] = true
	}
}

// match reports whether key is one of the rule's files, with the member
// folder it is under and its relative path after the inner components.
func (f *FolderRule) match(key string) (member, tail string, ok bool) {
	rest, found := strings.CutPrefix(key, f.Parent)
	if !found {
		return "", "", false
	}
	member, inside, found := strings.Cut(rest, "/")
	if !found {
		return "", "", false
	}
	f.once.Do(f.index)
	if !f.names[member] {
		return "", "", false
	}
	if shape, ok := tailShape(inside, member); !ok || !f.tails[shape] {
		return "", "", false
	}
	tail = inside
	for range f.Inner {
		_, tail, _ = strings.Cut(tail, "/")
	}
	return member, tail, true
}

// wellFormed reports whether the rule is one a count can apply with
// captures fields: a folder or no parent, literal inner components or
// ownName, literal member names that each spell Key= and a value where
// there is a key, relative shapes that each begin with the inner
// components and hold a component after them, at most TemplateDepthLimit
// components in its path, and one capture for the member, one for each
// ownName and one for the rest. The parent, the key and the member names
// are names as a listing spells them, which may hold ownName but no
// capture mark; an inner component is read as a shape, in which ownName
// stands for the member.
func (f *FolderRule) wellFormed(captures int) bool {
	literal := func(s string) bool { return !strings.Contains(s, mark) }
	if f.Parent != "" && !strings.HasSuffix(f.Parent, "/") || !literal(f.Parent) || !literal(f.Key) || strings.ContainsAny(f.Key, "=/") || len(f.Names) == 0 || len(f.Tails) == 0 {
		return false
	}
	inner := ""
	if len(f.Inner) > 0 {
		inner = strings.Join(f.Inner, "/") + "/"
	}
	for _, t := range f.Tails {
		if rest, ok := strings.CutPrefix(t, inner); !ok || rest == "" {
			return false
		}
	}
	own := 0
	for _, c := range f.Inner {
		switch {
		case c == ownName:
			own++
		case c == "" || strings.ContainsAny(c, mark+ownName+"/"):
			return false
		}
	}
	for _, name := range f.Names {
		if !literal(name) || strings.Contains(name, "/") || f.Key != "" && (!strings.HasPrefix(name, f.Key+"=") || name == f.Key+"=") {
			return false
		}
	}
	return captures == 2+own && len(f.path()) <= TemplateDepthLimit
}

// member is the capture of a member folder's name: its value after Key=,
// a field named by the key, or the whole name.
func (f *FolderRule) member(name string) part {
	if f.Key != "" {
		return part{shape: f.Key + "=" + mark + "p", values: []string{name[len(f.Key)+1:]}}
	}
	return part{shape: mark + "f", values: []string{name}}
}

// parts are the captures of a file the rule accepts, in template order.
func (f *FolderRule) parts(member, tail string) []part {
	ps := []part{f.member(member)}
	for _, c := range f.Inner {
		if c == ownName {
			ps = append(ps, f.member(member))
		}
	}
	return append(ps, part{shape: mark + "r", values: []string{tail}})
}

// path is the rule as template segments.
func (f *FolderRule) path() []rule {
	var path []rule
	if f.Parent != "" {
		for _, c := range strings.Split(strings.TrimSuffix(f.Parent, "/"), "/") {
			path = append(path, rule{Shape: c})
		}
	}
	own := mark + "f"
	if f.Key != "" {
		own = f.Key + "=" + mark + "p"
	}
	path = append(path, rule{Shape: own})
	for _, c := range f.Inner {
		if c == ownName {
			c = own
		}
		path = append(path, rule{Shape: c})
	}
	return append(path, rule{Shape: mark + "r"})
}

// sharedKey is the key that every name spells as key=value, each value
// not empty, or "".
func sharedKey(names []string) string {
	key, _, _ := strings.Cut(names[0], "=")
	for _, name := range names {
		k, v, ok := strings.Cut(name, "=")
		if !ok || k != key || k == "" || v == "" {
			return ""
		}
	}
	return key
}

// tailShape is the relative shape of the path inside a member folder:
// each component's scanner route, the member's own name, where no letter
// or digit adjoins it, standing as ownName, so that bamQC/S1/step-001.txt
// under S1/ has the shape of bamQC/S2/step-002.txt under S2/. A path that
// has ownName itself has none.
func tailShape(inside, name string) (string, bool) {
	if strings.Contains(inside, ownName) {
		return "", false
	}
	masked := maskName(inside, name)
	var b strings.Builder
	for {
		c, rest, dir := strings.Cut(masked, "/")
		b.WriteString(routeShape(spellOneDigits(scanSegment(c, dir))))
		if !dir {
			return b.String(), true
		}
		b.WriteByte('/')
		masked = rest
	}
}

// spellOneDigits is the shape of p with each oneDigit capture spelled as its
// value: a relative path reads those numbers literally.
func spellOneDigits(p part) string {
	if !strings.Contains(p.shape, oneDigitMark) {
		return p.shape
	}
	var b strings.Builder
	shape := p.shape
	for k := 0; ; k++ {
		i := strings.IndexByte(shape, 0)
		if i < 0 {
			b.WriteString(shape)
			return b.String()
		}
		b.WriteString(shape[:i])
		if shape[i+1] == oneDigit {
			b.WriteString(p.values[k])
		} else {
			b.WriteString(shape[i : i+2])
		}
		shape = shape[i+2:]
	}
}

// maskName replaces each occurrence of name in s that no letter or digit
// adjoins with ownName.
func maskName(s, name string) string {
	if name == "" {
		return s
	}
	var b strings.Builder
	at := 0
	for i := 0; i <= len(s)-len(name); {
		j := strings.Index(s[i:], name)
		if j < 0 {
			break
		}
		j += i
		end := j + len(name)
		if (j == 0 || !alnum(s[j-1])) && (end == len(s) || !alnum(s[end])) {
			b.WriteString(s[at:j])
			b.WriteString(ownName)
			at, i = end, end
			continue
		}
		i = j + 1
	}
	if at == 0 {
		return s
	}
	b.WriteString(s[at:])
	return b.String()
}

func alnum(c byte) bool { return letter(c) || digit(c) }

// addFolder counts one file of a repeated-folder row.
func (t *tally) addFolder(f *FolderRule, key, member, tail string, x Example, m Measure, scopeNames uint64) {
	ps := f.parts(member, tail)
	fixed := make([]string, len(ps))
	if t.stats == nil {
		t.stats = make([]fieldCounter, len(ps))
	}
	t.checkEquality(ps[:len(ps)-1], []string{tail}, fixed)
	t.countFields(ps, 0, fixed, scopeNames, 1)
	observeFields(t, ps, 0)
	addM(&t.m, m)
	t.examples = example(t.examples, key)
	// The files of a row of repeated folders are at many depths, so the
	// cutoff of addMatched, for one depth, does not apply.
	t.bag.add(x)
	if t.members == nil {
		t.members = map[string]int64{}
	}
	if _, ok := t.members[member]; !ok {
		member = strings.Clone(member)
	}
	t.members[member]++
}

// largestMember is the files of the member folder with the most of them.
func (t *tally) largestMember() int64 {
	var n int64
	for _, c := range t.members {
		n = max(n, c)
	}
	return n
}

// repeats is what a row repeats: its files past one instance of what it
// describes, which is one file for a row of file names and the largest
// member folder for a repeated-folder row.
func repeats(row Row) int64 {
	if row.instance > 0 {
		return row.Measure.Count - row.instance
	}
	return row.Measure.Count - 1
}

// sibling is a folder of the sample and the relative paths under it, its
// own name masked, each with its files.
type sibling struct {
	name   string
	lo, hi int
	tails  map[string]int
	// shapes is the relative shape of each sample name, by its index
	// less lo, "" where it has none.
	shapes []string
}

// read reads the relative shape of each of the folder's sample names,
// whose folder ends at at, and counts its names by shape.
func (k *sibling) read(items sampleHeap, at int) {
	k.tails = map[string]int{}
	k.shapes = make([]string, k.hi-k.lo)
	for i := k.lo; i < k.hi; i++ {
		if shape, ok := tailShape(items[i].x.Key[at+len(k.name)+1:], k.name); ok {
			k.shapes[i-k.lo] = shape
			k.tails[shape]++
		}
	}
}

// folderSearch is one search for repeated folders in the sample: the
// sample, the leaf models and the one each sample entry is in, the
// clusters left out (excluded, by folderKey), and the work of the request.
type folderSearch struct {
	*folderWork
	items    sampleHeap
	leaves   []*model
	owner    []int32
	excluded map[string]bool
}

// folderWork is the comparison budget that one request has spent on
// repeated folders (folderWorkLimit), over every search of its sample and
// the check of the sample's overlaps (sampleOverlaps), and the context
// that ends it.
type folderWork struct {
	ctx  context.Context
	done int
}

// afford charges n units of work to the request, or reports that they
// would take it past folderWorkLimit, or that its context ended; then no
// other step is taken. The cost of a step is known before it is taken, so
// that where the work stops does not depend on map order.
func (w *folderWork) afford(n int) bool {
	if w.done+n > folderWorkLimit || w.ctx.Err() != nil {
		w.done = folderWorkLimit
		return false
	}
	w.done += n
	return true
}

// folderKey names a repeated folder by its parent and member names, the
// same in every search of one sample.
func folderKey(f *FolderRule) string {
	return f.Parent + "\x00" + strings.Join(f.Names, "\x00")
}

// withFolders finds the repeated folders of the sample, admits those that
// the groups of rows of file names leave unsummed in files and in bytes,
// leaving out those named in excluded, and returns their models first,
// then the leaf models that keep a sample file of their own, at most
// FrozenRouteLimit in all. When its context ends, or no repeated folder
// is admitted, it returns the leaf models.
func withFolders(work *folderWork, items sampleHeap, leaves []*model, distinct int, reasons map[string]bool, excluded map[string]bool) ([]*model, int) {
	ctx := work.ctx
	s := &folderSearch{folderWork: work, items: items, leaves: leaves, owner: make([]int32, len(items)), excluded: excluded}
	for i := range s.owner {
		s.owner[i] = -1
	}
	for mi, m := range leaves {
		for _, it := range m.items {
			s.owner[it] = int32(mi)
		}
	}
	var folders []*model

	var walk func(lo, hi, at int)
	walk = func(lo, hi, at int) {
		if ctx.Err() != nil {
			return
		}
		var kids []*sibling
		for i := lo; i < hi; {
			key := items[i].x.Key
			j := strings.IndexByte(key[at:], '/')
			if j < 0 {
				i++
				continue
			}
			prefix := key[:at+j+1]
			end := i + 1
			for end < hi && strings.HasPrefix(items[end].x.Key, prefix) {
				end++
			}
			kids = append(kids, &sibling{name: key[at : at+j], lo: i, hi: end})
			i = end
		}

		var candidates []*sibling
		for _, k := range kids {
			if k.hi-k.lo >= 2 {
				candidates = append(candidates, k)
			}
		}
		slices.SortStableFunc(candidates, func(a, b *sibling) int {
			if n, m := a.hi-a.lo, b.hi-b.lo; n != m {
				return m - n
			}
			return strings.Compare(a.name, b.name)
		})
		candidates = candidates[:min(len(candidates), folderSiblingLimit)]

		admitted := map[*sibling]bool{}
		files := 0
		for _, k := range candidates {
			files += k.hi - k.lo
		}
		if len(candidates) >= 2 && s.afford(files) {
			for _, k := range candidates {
				k.read(items, at)
			}
			for _, members := range s.clusters(candidates) {
				parent := items[members[0].lo].x.Key[:at]
				if m := s.admit(members, parent); m != nil {
					folders = append(folders, m)
					for _, k := range m.members {
						admitted[k] = true
					}
				}
			}
			for _, k := range candidates {
				k.tails, k.shapes = nil, nil
			}
		}
		for _, k := range kids {
			if !admitted[k] {
				walk(k.lo, k.hi, at+len(k.name)+1)
			}
		}
	}
	walk(0, len(items), 0)
	if len(folders) == 0 || ctx.Err() != nil {
		return leaves, distinct
	}

	// A repeated folder stays only where it would rank among the rows an
	// answer shows, at most folderModelLimit of them, so that it does not
	// take a candidate's place or claim files only to leave them outside;
	// of those with one template, which an answer could not tell apart,
	// the first ranked stays and ambiguous_title says so. The others claim
	// nothing and are not counted as found.
	slices.SortStableFunc(folders, func(a, b *model) int {
		if c := order(a, b, "blended"); c != 0 {
			return c
		}
		return strings.Compare(folderKey(a.folder), folderKey(b.folder))
	})
	titles := map[string]bool{}
	var shown []*model
	for _, f := range folders {
		if titles[f.row.Template] {
			reasons["ambiguous_title"] = true
			continue
		}
		titles[f.row.Template] = true
		ahead := len(shown)
		for _, m := range leaves {
			if preferModel(m, f, "blended") {
				ahead++
			}
		}
		if ahead < TemplateMaxRows && len(shown) < folderModelLimit {
			shown = append(shown, f)
		}
	}
	folders = shown
	if len(folders) == 0 {
		return leaves, distinct
	}
	displaced := map[int32]bool{}
	for _, m := range folders {
		for _, o := range m.displaced {
			displaced[o] = true
		}
		m.members, m.displaced = nil, nil
	}
	distinct += len(folders)
	if distinct > FrozenRouteLimit {
		reasons["model_limit"] = true
	}
	claimed := make([]bool, len(items))
	for _, m := range folders {
		for _, i := range m.items {
			claimed[i] = true
		}
	}

	var kept []*model
	for o, m := range leaves {
		if !displaced[int32(o)] && slices.ContainsFunc(m.items, func(i int32) bool { return !claimed[i] }) {
			kept = append(kept, m)
		}
	}
	if over := len(folders) + len(kept) - FrozenRouteLimit; over > 0 {
		kept = trimLeaves(kept, over)
		reasons["model_limit"] = true
	}
	return append(folders, kept...), distinct
}

// sampleOverlaps are the repeated-folder rows of models, by folderKey,
// that hold a sample file that a row of file names beside them accepts
// too, whichever row of file names accepts it first. The check is charged
// to work by the files those rows hold before it is made. Where the work
// left does not cover it, or the context ends, it finds none, and the
// recount alone looks for such a file. Where it is made and the listing
// is all in the sample, the listing has no other such file.
func sampleOverlaps(work *folderWork, items sampleHeap, models []*model) map[string]bool {
	held := 0
	for _, m := range models {
		if m.folder != nil {
			held += len(m.items)
		}
	}
	if held == 0 || !work.afford(held) {
		return nil
	}
	var overlaps map[string]bool
	var beside dirCache
	for _, m := range models {
		if m.folder == nil {
			break
		}
		for n, i := range m.items {
			if n%1024 == 0 && work.ctx.Err() != nil {
				return nil
			}
			if r, _, _ := beside.lookup(items[i].x.Key, models, nil); r != nil {
				if overlaps == nil {
					overlaps = map[string]bool{}
				}
				overlaps[folderKey(m.folder)] = true
				break
			}
		}
	}
	return overlaps
}

// trimLeaves leaves out n leaf models, those last by files among the ones
// that are not among the 12 with the most bytes, which discoverRefusing keeps
// for their bytes.
func trimLeaves(leaves []*model, n int) []*model {
	byBytes := slices.Clone(leaves)
	slices.SortStableFunc(byBytes, func(a, b *model) int { return order(a, b, "bytes") })
	large := map[*model]bool{}
	for _, m := range byBytes[:min(len(byBytes), 12)] {
		large[m] = true
	}
	byFiles := slices.Clone(leaves)
	slices.SortStableFunc(byFiles, func(a, b *model) int { return order(a, b, "blended") })
	drop := map[*model]bool{}
	for i := len(byFiles) - 1; i >= 0 && len(drop) < n; i-- {
		if !large[byFiles[i]] {
			drop[byFiles[i]] = true
		}
	}
	for i := len(byFiles) - 1; i >= 0 && len(drop) < n; i-- {
		drop[byFiles[i]] = true
	}
	return slices.DeleteFunc(leaves, func(m *model) bool { return drop[m] })
}

func order(a, b *model, by string) int {
	switch {
	case preferModel(a, b, by):
		return -1
	case preferModel(b, a, by):
		return 1
	}
	return 0
}

// clusters groups siblings whose subtrees repeat one another. Each cluster
// has a core, the relative paths that every member has, and the core holds
// at least half of each member's sampled files. A sibling joins a cluster
// only against that one core, so two folders that share nothing are never
// put together through a third. Each step is charged before it is taken:
// a seed by the siblings that share its paths, a sibling by its paths for
// each member it is checked against.
func (s *folderSearch) clusters(candidates []*sibling) [][]*sibling {
	byTail := map[string][]int{}
	for i, k := range candidates {
		for t := range k.tails {
			byTail[t] = append(byTail[t], i)
		}
	}
	files := func(k *sibling) int { return k.hi - k.lo }

	assigned := make([]bool, len(candidates))
	var out [][]*sibling
	for i, seed := range candidates {
		if assigned[i] {
			continue
		}
		cost := len(seed.tails)
		for t := range seed.tails {
			cost += len(byTail[t])
		}
		if !s.afford(cost) {
			return out
		}
		overlap := map[int]int{}
		for t := range seed.tails {
			for _, o := range byTail[t] {
				if o != i && !assigned[o] {
					overlap[o] += candidates[o].tails[t]
				}
			}
		}
		var others []int
		for o, n := range overlap {
			if 2*n >= files(candidates[o]) {
				others = append(others, o)
			}
		}
		if len(others) == 0 {
			continue
		}
		slices.Sort(others)

		core := map[string]bool{}
		for t := range seed.tails {
			core[t] = true
		}
		members := []*sibling{seed}
		for _, o := range others {
			c := candidates[o]
			if !s.afford(len(c.tails) * (len(members) + 1)) {
				return out
			}
			next := make([]int, len(members))
			in := 0
			var common []string
			for t, n := range c.tails {
				if !core[t] {
					continue
				}
				common = append(common, t)
				in += n
				for j, m := range members {
					next[j] += m.tails[t]
				}
			}
			ok := 2*in >= files(c) && in >= 2
			for j, m := range members {
				ok = ok && 2*next[j] >= files(m) && next[j] >= 2
			}
			if !ok {
				continue
			}
			core = make(map[string]bool, len(common))
			for _, t := range common {
				core[t] = true
			}
			members = append(members, c)
		}
		if len(members) < 2 || len(core) < 2 {
			continue
		}
		assigned[i] = true
		for _, m := range members[1:] {
			assigned[slices.Index(candidates, m)] = true
		}
		out = append(out, members)
	}
	return out
}

// admit turns a cluster into a repeated-folder model, or nil: it weighs
// the cluster once (weigh) and admits it (admitAs). Where groups of rows
// of file names that hold names outside the cluster's folders, but fewer
// than inside them, keep their names from the rule, it also admits the
// rule that takes those names instead, displacing the groups' rows, and
// keeps that one where it holds more of the sample than the first rule
// and the groups it displaces would in an answer (displacing). So a
// repeated folder stays one row where more groups than an answer shows
// would take its names, and stays apart from groups an answer shows.
func (s *folderSearch) admit(members []*sibling, parent string) *model {
	c := s.weigh(members, parent)
	if c == nil {
		return nil
	}
	kept, displaceable, _ := s.admitAs(c, false)
	if !displaceable {
		return kept
	}
	taken, _, groups := s.admitAs(c, true)
	if taken == nil {
		return kept
	}
	held := 0
	if kept != nil {
		held = len(kept.items)
	}
	if !displacing(len(taken.items), held, kept != nil, groups) {
		return kept
	}
	return taken
}

// displacing reports whether a rule that holds taken sample names, and
// displaces groups of rows of file names that hold the given names each,
// is kept instead of a rule that holds held names (kept), or of none: it
// is where taken is more than held and the names of the groups that an
// answer would show beside the rule kept, the most first, at most
// TemplateMaxRows less the rule kept's own row.
func displacing(taken, held int, kept bool, groups []int) bool {
	shown := TemplateMaxRows
	if kept {
		shown--
	}
	groups = slices.Clone(groups)
	slices.Sort(groups)
	slices.Reverse(groups)
	for _, n := range groups[:min(len(groups), shown)] {
		held += n
	}
	return taken > held
}

// leafGroup is a group of rows of file names (TableGroups) as a cluster
// holds it: its sample names whose relative shapes two members or more
// share, and their bytes; what it repeats inside the cluster's folders;
// its names inside those folders and elsewhere; and its rows.
type leafGroup struct {
	files, bytes, repeats int64
	inside, outside       int64
	leaves                []int32
}

// clusterWeight is what admission learns of a cluster before it decides
// which groups keep their names: how many members have each relative
// shape, the names whose shape two members or more share and their
// bytes, and the groups of rows of file names that hold the names.
type clusterWeight struct {
	members            []*sibling
	parent             string
	support            map[string]int
	sharedFiles, bytes int64
	byBytes            bool
	groups             []*leafGroup
}

// large reports whether a group holds a quarter of the cluster's shared
// files, or of their bytes.
func (c *clusterWeight) large(g *leafGroup) bool {
	return atLeast(g.files, c.sharedFiles, 4) || c.byBytes && atLeast(g.bytes, c.bytes, 4)
}

// displaceable reports whether a group that is not large holds names
// outside the cluster's folders, but fewer than inside them.
func (c *clusterWeight) displaceable(g *leafGroup) bool {
	return !c.large(g) && g.outside > 0 && g.outside < g.inside
}

// weigh weighs a cluster where it has two members or more and the work
// left allows it, and where the groups of rows of file names that an
// answer would show fail to sum it up, in files and in bytes; otherwise
// it returns nil.
func (s *folderSearch) weigh(members []*sibling, parent string) *clusterWeight {
	items, leaves, owner := s.items, s.leaves, s.owner
	files := 0
	for _, m := range members {
		files += m.hi - m.lo
	}
	if len(members) < 2 || !s.afford(4*files) {
		return nil
	}
	c := &clusterWeight{members: members, parent: parent, support: map[string]int{}}
	for _, m := range members {
		for t := range m.tails {
			c.support[t]++
		}
	}

	// What the rows of file names hold of the cluster, and of its folders.
	type held struct{ files, bytes, inside int64 }
	byLeaf := map[int32]*held{}
	sized := true
	for _, m := range members {
		for i := m.lo; i < m.hi; i++ {
			if o := owner[i]; o >= 0 {
				if byLeaf[o] == nil {
					byLeaf[o] = new(held)
				}
				byLeaf[o].inside++
			}
			if t := m.shapes[i-m.lo]; t == "" || c.support[t] < 2 {
				continue
			}
			size := items[i].x.Size
			sized = sized && size >= 0
			c.sharedFiles++
			c.bytes += max(size, 0)
			if o := owner[i]; o >= 0 {
				byLeaf[o].files++
				byLeaf[o].bytes += max(size, 0)
			}
		}
	}

	// The groups an answer would show those rows in: rows whose titles
	// differ only by their suffix are one group (TableGroups). A row that
	// holds none of the cluster's shared names is in none: the rule takes
	// none of its names, so it neither keeps nor gives up any.
	var heldBy []int32
	for o, h := range byLeaf {
		if h.files > 0 {
			heldBy = append(heldBy, o)
		}
	}
	slices.SortFunc(heldBy, func(a, b int32) int {
		if c := order(leaves[a], leaves[b], "blended"); c != 0 {
			return c
		}
		return int(a - b)
	})
	rows := make([]Row, len(heldBy))
	for j, o := range heldBy {
		rows[j] = leaves[o].row
	}
	for _, js := range TableGroups(rows) {
		g := new(leafGroup)
		for _, j := range js {
			o := heldBy[j]
			h := byLeaf[o]
			g.files += h.files
			g.bytes += h.bytes
			g.repeats += h.files - 1
			g.inside += h.inside
			g.outside += int64(len(leaves[o].items)) - h.inside
			g.leaves = append(g.leaves, o)
		}
		c.groups = append(c.groups, g)
	}
	top := func(by func(*leafGroup) int64) (n int64) {
		v := make([]int64, 0, len(c.groups))
		for _, g := range c.groups {
			v = append(v, by(g))
		}
		slices.Sort(v)
		slices.Reverse(v)
		for _, x := range v[:min(len(v), folderLeafGroups)] {
			n += x
		}
		return n
	}
	c.byBytes = sized && c.bytes > 0
	if atLeast(top(func(g *leafGroup) int64 { return g.files }), c.sharedFiles, 2) ||
		c.byBytes && atLeast(top(func(g *leafGroup) int64 { return g.bytes }), c.bytes, 2) {
		return nil
	}
	return c
}

// admitAs turns a weighed cluster into a repeated-folder model. Its rule
// supports the relative paths that two members or more share and that no
// useful group of rows of file names holds, and those that every member
// shares hold at least half of what the rule may take in each member; a
// member that falls short leaves the cluster, which is weighed again. It
// returns nil where too little is left. A group that also holds names
// outside the cluster's folders, but fewer than inside them, keeps its
// names, or with displace is displaced: the rule takes its relative paths
// and its rows leave the answer where the model stays (model.displaced).
// It reports whether there was such a group, and with displace the names
// that each displaced group holds.
func (s *folderSearch) admitAs(c *clusterWeight, displace bool) (*model, bool, []int) {
	items, owner := s.items, s.owner
	members, parent, support := c.members, c.parent, c.support

	// A group keeps its files, and their relative paths leave the rule,
	// where it holds a quarter of the cluster's files or bytes, or holds
	// files outside the cluster's folders too, so that the rule does not
	// split it; with displace, one with fewer files outside than inside
	// is displaced instead.
	keep := map[int32]bool{}
	var replaced []int64
	var displaced []int32
	var groups []int
	displaceable := false
	for _, g := range c.groups {
		d := c.displaceable(g)
		displaceable = displaceable || d
		switch {
		case c.large(g) || g.outside > 0 && !(displace && d):
			for _, o := range g.leaves {
				keep[o] = true
			}
			continue
		case g.outside > 0:
			displaced = append(displaced, g.leaves...)
			groups = append(groups, int(g.inside+g.outside))
		}
		replaced = append(replaced, g.repeats)
	}
	removed := map[string]bool{}
	for _, m := range members {
		for i := m.lo; i < m.hi; i++ {
			if o := owner[i]; o >= 0 && keep[o] {
				if t := m.shapes[i-m.lo]; t != "" {
					removed[t] = true
				}
			}
		}
	}

	// The rule takes the shapes two members or more share and no kept
	// group holds. In each member, those that every member shares hold at
	// least half of the files the rule may take there.
	var tails []string
	for t, n := range support {
		if n >= 2 && !removed[t] {
			tails = append(tails, t)
		}
	}
	slices.Sort(tails)
	// This check and the claim count below each visit every member's
	// shapes once; a shape every member has is one that each of them
	// added to its support. The passes over the cluster's files, here and
	// in the tally of the rule, are the work charged when it was weighed,
	// four units a file.
	cost := 0
	for _, m := range members {
		cost += 2 * len(m.tails)
	}
	if !s.afford(cost) {
		return nil, displaceable, nil
	}
	var fit []*sibling
	for _, m := range members {
		claimable, core := 0, 0
		for t, n := range m.tails {
			if removed[t] || support[t] < 2 {
				continue
			}
			claimable += n
			if support[t] == len(members) {
				core += n
			}
		}
		if 2*core >= claimable && core >= 2 {
			fit = append(fit, m)
		}
	}
	if len(fit) < len(members) {
		sub := s.weigh(fit, parent)
		if sub == nil {
			return nil, displaceable, nil
		}
		m, d, g := s.admitAs(sub, displace)
		return m, d || displaceable, g
	}

	// The groups the rule replaces repeat their files less one a row, as
	// many of them as an answer holds.
	slices.Sort(replaced)
	slices.Reverse(replaced)
	var leafRepeats int64
	for _, n := range replaced[:min(len(replaced), TemplateMaxRows)] {
		leafRepeats += n
	}
	tailSet := make(map[string]bool, len(tails))
	for _, t := range tails {
		tailSet[t] = true
	}
	// Every member holds names of the rule: two or more of its core.
	var claim, largest int64
	for _, m := range members {
		var n int64
		for t, c := range m.tails {
			if tailSet[t] {
				n += int64(c)
			}
		}
		claim += n
		largest = max(largest, n)
	}
	// Four groups could describe four shapes or fewer, and the rule must
	// repeat more than the groups it replaces (repeats).
	if len(tails) <= folderLeafGroups || claim-largest <= leafRepeats {
		return nil, displaceable, nil
	}

	f := &FolderRule{Parent: parent, Inner: innerPrefix(tails), Tails: tails}
	for _, m := range members {
		f.Names = append(f.Names, m.name)
	}
	slices.Sort(f.Names)
	if s.excluded[folderKey(f)] {
		return nil, displaceable, nil
	}
	f.Key = sharedKey(f.Names)
	path := f.path()

	var g tally
	var claimed []int32
	for _, m := range members {
		for i := m.lo; i < m.hi; i++ {
			it := items[i]
			member, tail, ok := f.match(it.x.Key)
			if !ok {
				continue
			}
			claimed = append(claimed, int32(i))
			g.addFolder(f, it.x.Key, member, tail, it.x, it.measure(), uint64(len(items)))
		}
	}
	row := renderRow(path, &g)
	return &model{path: path, guards: g.fields, row: row, folder: f, items: claimed, members: members, displaced: displaced}, displaceable, groups
}

// innerPrefix is the components that every tail begins with before its
// last, each literal or the member's own name (ownName), as many as the
// limit of fields leaves room for. It stops at an empty component, which
// a template shows as part of the relative path.
func innerPrefix(tails []string) []string {
	var inner []string
	at := 0
	fields := 2
	for {
		first := tails[0]
		i := strings.IndexByte(first[at:], '/')
		if i <= 0 {
			return inner
		}
		c := first[at : at+i+1]
		for _, t := range tails[1:] {
			if !strings.HasPrefix(t[at:], c) {
				return inner
			}
		}
		name := c[:len(c)-1]
		switch {
		case name == ownName && fields < TemplateMaxFields:
			fields++
		case strings.Contains(name, ownName) || strings.Contains(name, mark):
			return inner
		}
		inner = append(inner, name)
		at += len(c)
	}
}
