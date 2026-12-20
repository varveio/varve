// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"maps"
	"math"
	"slices"
	"strconv"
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
	// the relative paths read and compared for siblings in admission.
	// Past it, no other repeated folder is looked for. Walking the
	// sample's folders, and counting it against the rules found
	// (claimSample), is not charged; the sample, the depth and the key
	// length bound it.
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

// wellFormed reports whether a count can apply the rule with captures
// fields: a folder or no parent, literal names that spell Key= and a value
// where there is a key, inner components that are literal or ownName, tails
// that each go on past them, at most TemplateDepthLimit components, and one
// capture for the member, each ownName and the rest.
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
	rest := p.shape
	for k, c := range captures(p.shape) {
		b.WriteString(c.literal)
		if c.kind == oneDigit {
			b.WriteString(p.values[k])
		} else {
			b.WriteByte(0)
			b.WriteByte(c.kind)
		}
		rest = c.rest
	}
	b.WriteString(rest)
	return b.String()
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

type folderWorkStage string

const (
	workStageRead   folderWorkStage = "read"
	workStageSeed   folderWorkStage = "seed"
	workStageExtend folderWorkStage = "extend"
	workStageWeigh  folderWorkStage = "weigh"
	workStageFit    folderWorkStage = "fit"
)

// folderWork is the comparison budget that one request has spent on
// repeated folders (folderWorkLimit), over every search of its sample,
// and the context that ends it.
type folderWork struct {
	ctx         context.Context
	done        int
	limit       int // 0 uses folderWorkLimit; < 0 is unbounded (tests/bench only)
	exhausted   bool
	exhaustedAt folderWorkStage
}

type folderWorkStats struct {
	Done        int
	Limit       int
	Exhausted   bool
	ExhaustedAt folderWorkStage
}

func (w *folderWork) budget() int {
	switch {
	case w.limit < 0:
		return math.MaxInt
	case w.limit > 0:
		return w.limit
	default:
		return folderWorkLimit
	}
}

func (w *folderWork) stats() folderWorkStats {
	return folderWorkStats{
		Done:        w.done,
		Limit:       w.budget(),
		Exhausted:   w.exhausted,
		ExhaustedAt: w.exhaustedAt,
	}
}

// affordAt charges n units of work at stage to the request, or reports that
// they would take it past its budget, or that its context ended; then no
// other step is taken. The cost of a step is known before it is taken, so
// that where the work stops does not depend on map order.
func (w *folderWork) affordAt(stage folderWorkStage, n int) bool {
	limit := w.budget()
	if w.ctx.Err() != nil {
		w.done = limit
		return false
	}
	if n > limit-w.done {
		if !w.exhausted {
			w.exhausted = true
			w.exhaustedAt = stage
		}
		w.done = limit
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
	s := &folderSearch{folderWork: work, items: items, leaves: leaves, owner: make([]int32, len(items)), excluded: excluded}
	for i := range s.owner {
		s.owner[i] = -1
	}
	for mi, m := range leaves {
		for _, it := range m.items {
			s.owner[it] = int32(mi)
		}
	}
	folders := s.walk(nil, 0, len(items), 0)
	if len(folders) == 0 || work.ctx.Err() != nil {
		return leaves, distinct
	}
	folders = shownFolders(folders, leaves, reasons)
	if len(folders) == 0 {
		return leaves, distinct
	}
	displaced := map[int32]bool{}
	for _, m := range folders {
		for _, g := range m.displaced {
			for _, o := range g {
				displaced[o] = true
			}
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

// walk appends to found the repeated folders admitted among the folders
// of the sample names lo to hi, which share their first at bytes, and
// below them, and returns it. A folder admitted is not walked into, and
// nothing is walked once the work is spent, since no folder could then be
// admitted.
func (s *folderSearch) walk(found []*model, lo, hi, at int) []*model {
	if s.done >= s.budget() || s.ctx.Err() != nil {
		return found
	}
	items := s.items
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
	if len(candidates) >= 2 && s.affordAt(workStageRead, files) {
		for _, k := range candidates {
			k.read(items, at)
		}
		for _, members := range s.clusters(candidates) {
			parent := items[members[0].lo].x.Key[:at]
			if m := s.admit(members, parent); m != nil {
				found = append(found, m)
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
			found = s.walk(found, k.lo, k.hi, at+len(k.name)+1)
		}
	}
	return found
}

// shownFolders is the repeated folders that stay: those that would rank
// among the rows an answer shows, at most folderModelLimit of them, and of
// those with one template only the first ranked, which ambiguous_title
// then reports. The others claim nothing and are not counted as found.
func shownFolders(folders, leaves []*model, reasons map[string]bool) []*model {
	slices.SortStableFunc(folders, func(a, b *model) int {
		if c := order(a, b, rankByCountThenBytes); c != 0 {
			return c
		}
		return strings.Compare(folderKey(a.folder), folderKey(b.folder))
	})
	titles := map[string]bool{} // whether the first of the template stays
	var shown []*model
	for _, f := range folders {
		if stays, ok := titles[f.row.Template]; ok {
			if stays {
				reasons["ambiguous_title"] = true
			}
			continue
		}
		ahead := len(shown)
		for _, m := range leaves {
			if preferModel(m, f, rankByCountThenBytes) {
				ahead++
			}
		}
		stays := ahead < TemplateMaxRows && len(shown) < folderModelLimit
		titles[f.row.Template] = stays
		if stays {
			shown = append(shown, f)
		}
	}
	return shown
}

// trimLeaves leaves out n leaf models, those last by files among the ones
// that are not among the 12 with the most bytes, which discoverRefusing keeps
// for their bytes.
func trimLeaves(leaves []*model, n int) []*model {
	byBytes := slices.Clone(leaves)
	slices.SortStableFunc(byBytes, func(a, b *model) int { return order(a, b, rankByBytes) })
	large := map[*model]bool{}
	for _, m := range byBytes[:min(len(byBytes), 12)] {
		large[m] = true
	}
	byFiles := slices.Clone(leaves)
	slices.SortStableFunc(byFiles, func(a, b *model) int { return order(a, b, rankByCountThenBytes) })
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

func order(a, b *model, by rankOrder) int {
	switch {
	case preferModel(a, b, by):
		return -1
	case preferModel(b, a, by):
		return 1
	}
	return 0
}

// sigGroup collects siblings with the same sampled file count and identical
// shape-count maps. Because every member of a group has the same counts and
// shapes, they pass or fail another seed's core check together; seeding still
// walks candidates in order so a failed seed group can retry after another
// cluster assigns candidates.
type sigGroup struct {
	rep      *sibling // first candidate in this group
	files    int      // sampled files in each member (hi - lo)
	members  []int    // candidate indices in ascending order
	eligible bool     // true iff total valid tails >= 2 and >= half of files
}

// sigKey builds a collision-free canonical key for a sibling's sampled file
// count and relative shape-count map.
func sigKey(files int, tails map[string]int, keys []string, buf *strings.Builder) (string, []string) {
	keys = keys[:0]
	for t := range tails {
		keys = append(keys, t)
	}
	slices.Sort(keys)
	buf.Reset()
	buf.WriteString(strconv.Itoa(files))
	for _, t := range keys {
		buf.WriteByte(':')
		buf.WriteString(strconv.Itoa(len(t)))
		buf.WriteByte(':')
		buf.WriteString(t)
		buf.WriteByte('=')
		buf.WriteString(strconv.Itoa(tails[t]))
	}
	return buf.String(), keys
}

// clusters groups siblings whose subtrees repeat one another. Each cluster
// has a core, the relative paths that every member has, and the core holds
// at least half of each member's sampled files. A sibling joins a cluster
// only against that one core, so two folders that share nothing are never
// put together through a third.
//
// Siblings with the same sampled file count and identical relative shape
// counts are grouped first so identical repeated folders are seeded and
// extended once per distinct shape rather than once per sibling; near-identical
// siblings that differ in even one shape remain separate groups and take the
// general pairwise path. Each step is charged before it is taken: reading the
// shapes is already charged by the caller, a seed is charged by the eligible
// groups that share its paths, and a group checked against a cluster is
// charged by its paths for each member group it is checked against.
func (s *folderSearch) clusters(candidates []*sibling) [][]*sibling {
	if len(candidates) < 2 {
		return nil
	}
	buckets := make(map[string]int, len(candidates))
	groups := make([]sigGroup, 0, len(candidates))
	groupOf := make([]int, len(candidates))
	var keyBuf strings.Builder
	var tailKeys []string

	for i, k := range candidates {
		files := k.hi - k.lo
		sum := 0
		for _, n := range k.tails {
			sum += n
		}
		key, nextKeys := sigKey(files, k.tails, tailKeys, &keyBuf)
		tailKeys = nextKeys
		gi, ok := buckets[key]
		if !ok {
			gi = len(groups)
			groups = append(groups, sigGroup{
				rep:      k,
				files:    files,
				members:  []int{i},
				eligible: 2*sum >= files && sum >= 2,
			})
			buckets[key] = gi
		} else {
			groups[gi].members = append(groups[gi].members, i)
		}
		groupOf[i] = gi
	}

	// Ineligible groups (see sigGroup.eligible) can never pass as a seed or as
	// a member of any cluster because a member's count inside the core is at
	// most its total valid tails, so omitting them from byTail is exact and
	// shrinks every seed scan.
	byTail := map[string][]int{}
	for gi := range groups {
		if !groups[gi].eligible {
			continue
		}
		for t := range groups[gi].rep.tails {
			byTail[t] = append(byTail[t], gi)
		}
	}

	assigned := make([]bool, len(groups))
	// failedAt[g] is -1 for permanent precheck failures, or epoch+1 when g
	// failed to form a cluster at epoch. Because nothing changes while epoch
	// is unchanged, later copies of g skip redundant seeding until some
	// cluster is accepted and increments epoch.
	failedAt := make([]int, len(groups))
	overlap := make([]int, len(groups))
	touched := make([]int, 0, len(groups))
	core := map[string]bool{}
	var otherGroups, memberGroups, next, restIdx []int
	epoch := 0
	var out [][]*sibling

	for seedIdx := range candidates {
		gi := groupOf[seedIdx]
		if assigned[gi] || failedAt[gi] < 0 || failedAt[gi] == epoch+1 {
			continue
		}
		seedG := &groups[gi]
		if !seedG.eligible || len(seedG.rep.tails) < 2 {
			failedAt[gi] = -1
			continue
		}
		cost := len(seedG.rep.tails)
		for t := range seedG.rep.tails {
			cost += len(byTail[t])
		}
		if !s.affordAt(workStageSeed, cost) {
			return out
		}
		touched = touched[:0]
		for t := range seedG.rep.tails {
			for _, og := range byTail[t] {
				if og == gi || assigned[og] {
					continue
				}
				if overlap[og] == 0 {
					touched = append(touched, og)
				}
				overlap[og] += groups[og].rep.tails[t]
			}
		}
		otherGroups = otherGroups[:0]
		for _, og := range touched {
			if 2*overlap[og] >= groups[og].files {
				otherGroups = append(otherGroups, og)
			}
			overlap[og] = 0
		}
		if len(otherGroups) == 0 && len(seedG.members) < 2 {
			failedAt[gi] = epoch + 1
			continue
		}

		memberGroups = append(memberGroups[:0], gi)
		totalMembers := len(seedG.members)
		if len(otherGroups) > 0 {
			slices.Sort(otherGroups)
			clear(core)
			for t := range seedG.rep.tails {
				core[t] = true
			}
			for _, og := range otherGroups {
				c := groups[og].rep
				if !s.affordAt(workStageExtend, len(c.tails)*(len(memberGroups)+1)) {
					return out
				}
				next = slices.Grow(next[:0], len(memberGroups))[:len(memberGroups)]
				clear(next)
				in := 0
				for t, n := range c.tails {
					if !core[t] {
						continue
					}
					in += n
					for j, mg := range memberGroups {
						next[j] += groups[mg].rep.tails[t]
					}
				}
				ok := 2*in >= groups[og].files && in >= 2
				for j, mg := range memberGroups {
					ok = ok && 2*next[j] >= groups[mg].files && next[j] >= 2
				}
				if !ok {
					continue
				}
				maps.DeleteFunc(core, func(t string, _ bool) bool {
					_, has := c.tails[t]
					return !has
				})
				memberGroups = append(memberGroups, og)
				totalMembers += len(groups[og].members)
			}
			if totalMembers < 2 || len(core) < 2 {
				failedAt[gi] = epoch + 1
				continue
			}
		}

		members := make([]*sibling, 1, totalMembers)
		members[0] = candidates[seedIdx]
		if len(memberGroups) == 1 {
			for _, idx := range seedG.members {
				if idx != seedIdx {
					members = append(members, candidates[idx])
				}
			}
		} else {
			restIdx = restIdx[:0]
			for _, mg := range memberGroups {
				for _, idx := range groups[mg].members {
					if idx != seedIdx {
						restIdx = append(restIdx, idx)
					}
				}
			}
			slices.Sort(restIdx)
			for _, idx := range restIdx {
				members = append(members, candidates[idx])
			}
		}
		for _, mg := range memberGroups {
			assigned[mg] = true
		}
		epoch++
		out = append(out, members)
	}
	return out
}

// admit turns a cluster into a repeated-folder model, or nil. Where groups
// of rows of file names could be displaced, it also admits the rule that
// displaces them, and keeps that one where it holds more of the sample than
// the first rule and the groups it displaces would in an answer.
func (s *folderSearch) admit(members []*sibling, parent string) *model {
	c := s.weigh(members, parent)
	if c == nil {
		return nil
	}
	kept, displaceable := s.admitAs(c, false)
	if !displaceable {
		return kept
	}
	taken, _ := s.admitAs(c, true)
	if taken == nil {
		return kept
	}
	held := 0
	if kept != nil {
		held = len(kept.items)
	}
	groups := make([]int, len(taken.displaced))
	for i, g := range taken.displaced {
		for _, o := range g {
			groups[i] += len(s.leaves[o].items)
		}
	}
	if !displacing(len(taken.items), held, kept != nil, groups) {
		return kept
	}
	return taken
}

// displacing reports whether a rule that holds taken sample names and
// displaces groups that hold the given names each is kept instead of one
// that holds held names (kept), or of none: taken must be more than held
// and the names of the largest groups an answer would show beside it.
func displacing(taken, held int, kept bool, groups []int) bool {
	shown := TemplateMaxRows
	if kept {
		shown--
	}
	return taken > held+sumLargest(groups, shown)
}

// sumLargest is the sum of the k largest of values.
func sumLargest[T int | int64](values []T, k int) T {
	values = slices.Clone(values)
	slices.Sort(values)
	slices.Reverse(values)
	var n T
	for _, v := range values[:min(len(values), k)] {
		n += v
	}
	return n
}

// leafGroup is a group of rows of file names (TableGroups) as a cluster
// holds it: its names whose relative shapes two members or more share and
// their bytes, what it repeats, its names inside the cluster's folders and
// elsewhere, and its rows.
type leafGroup struct {
	files, bytes, repeats int64
	inside, outside       int64
	leaves                []int32
}

// clusterWeight is what admission learns of a cluster: how many members
// have each relative shape, the names whose shape two members or more share
// and their bytes, and the groups of rows of file names that hold them.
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

// weigh weighs a cluster of two members or more, where the work left allows
// it and the groups that an answer would show fail to sum it up in files and
// in bytes; otherwise it returns nil.
func (s *folderSearch) weigh(members []*sibling, parent string) *clusterWeight {
	items, leaves, owner := s.items, s.leaves, s.owner
	files := 0
	for _, m := range members {
		files += m.hi - m.lo
	}
	if len(members) < 2 || !s.affordAt(workStageWeigh, 4*files) {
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
	// differ only by their suffix or pair as leaf sidecars are one group
	// (TableGroups). A row that holds none of the cluster's shared names is
	// in none: the rule takes none of its names, so it neither keeps nor
	// gives up any.
	var heldBy []int32
	for o, h := range byLeaf {
		if h.files > 0 {
			heldBy = append(heldBy, o)
		}
	}
	slices.SortFunc(heldBy, func(a, b int32) int {
		if c := order(leaves[a], leaves[b], rankByCountThenBytes); c != 0 {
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
	top := func(by func(*leafGroup) int64) int64 {
		v := make([]int64, 0, len(c.groups))
		for _, g := range c.groups {
			v = append(v, by(g))
		}
		return sumLargest(v, folderLeafGroups)
	}
	c.byBytes = sized && c.bytes > 0
	if atLeast(top(func(g *leafGroup) int64 { return g.files }), c.sharedFiles, 2) ||
		c.byBytes && atLeast(top(func(g *leafGroup) int64 { return g.bytes }), c.bytes, 2) {
		return nil
	}
	return c
}

// admitAs turns a weighed cluster into a repeated-folder model, or nil:
// it classifies the groups, with displace displacing those it may, and
// weighs the cluster again without the members that do not fit the rule
// until all do. It reports whether a cluster it weighed had a group it may
// displace (clusterWeight.displaceable).
func (s *folderSearch) admitAs(c *clusterWeight, displace bool) (m *model, displaceable bool) {
	for {
		displaceable = displaceable || slices.ContainsFunc(c.groups, c.displaceable)
		keep, displaced, replaced := c.classify(displace)
		tails, fit, ok := s.fitMembers(c, keep)
		if !ok {
			return nil, displaceable
		}
		if len(fit) == len(c.members) {
			return s.folderModel(c, tails, displaced, replaced), displaceable
		}
		if c = s.weigh(fit, c.parent); c == nil {
			return nil, displaceable
		}
	}
}

// classify returns the rows that keep their names, which the rule leaves
// out, the rows that are displaced, by group, and what each group the rule
// replaces repeats. A large group keeps its names, and so does one that
// holds names elsewhere too, unless displace displaces it.
func (c *clusterWeight) classify(displace bool) (keep map[int32]bool, displaced [][]int32, replaced []int64) {
	keep = map[int32]bool{}
	for _, g := range c.groups {
		switch {
		case c.large(g) || g.outside > 0 && !(displace && c.displaceable(g)):
			for _, o := range g.leaves {
				keep[o] = true
			}
			continue
		case g.outside > 0:
			displaced = append(displaced, g.leaves)
		}
		replaced = append(replaced, g.repeats)
	}
	return keep, displaced, replaced
}

// fitMembers returns, in order, the relative shapes that two members or
// more share and no row in keep holds, and the members in which the shapes
// every member shares hold half of those, two at least; or false where the
// work left does not allow it.
func (s *folderSearch) fitMembers(c *clusterWeight, keep map[int32]bool) ([]string, []*sibling, bool) {
	removed := map[string]bool{}
	for _, m := range c.members {
		for i := m.lo; i < m.hi; i++ {
			if o := s.owner[i]; o >= 0 && keep[o] {
				if t := m.shapes[i-m.lo]; t != "" {
					removed[t] = true
				}
			}
		}
	}
	var tails []string
	for t, n := range c.support {
		if n >= 2 && !removed[t] {
			tails = append(tails, t)
		}
	}
	slices.Sort(tails)
	// This check and the claim count of folderModel each visit every
	// member's shapes once. The passes over the cluster's files are the
	// work charged when it was weighed, four units a file.
	cost := 0
	for _, m := range c.members {
		cost += 2 * len(m.tails)
	}
	if !s.affordAt(workStageFit, cost) {
		return nil, nil, false
	}
	var fit []*sibling
	for _, m := range c.members {
		claimable, core := 0, 0
		for t, n := range m.tails {
			if removed[t] || c.support[t] < 2 {
				continue
			}
			claimable += n
			if c.support[t] == len(c.members) {
				core += n
			}
		}
		if 2*core >= claimable && core >= 2 {
			fit = append(fit, m)
		}
	}
	return tails, fit, true
}

// folderModel is the model of the rule of c that takes tails and displaces
// displaced, or nil where it has folderLeafGroups shapes or fewer, repeats
// no more than the groups it replaces (replaced), or excluded names it.
func (s *folderSearch) folderModel(c *clusterWeight, tails []string, displaced [][]int32, replaced []int64) *model {
	leafRepeats := sumLargest(replaced, TemplateMaxRows)
	tailSet := make(map[string]bool, len(tails))
	for _, t := range tails {
		tailSet[t] = true
	}
	// Every member holds names of the rule: two or more of its core.
	var claim, largest int64
	for _, m := range c.members {
		var n int64
		for t, k := range m.tails {
			if tailSet[t] {
				n += int64(k)
			}
		}
		claim += n
		largest = max(largest, n)
	}
	if len(tails) <= folderLeafGroups || claim-largest <= leafRepeats {
		return nil
	}

	f := &FolderRule{Parent: c.parent, Inner: innerPrefix(tails), Tails: tails}
	for _, m := range c.members {
		f.Names = append(f.Names, m.name)
	}
	slices.Sort(f.Names)
	if s.excluded[folderKey(f)] {
		return nil
	}
	f.Key = sharedKey(f.Names)
	path := f.path()

	var g tally
	var claimed []int32
	for _, m := range c.members {
		for i := m.lo; i < m.hi; i++ {
			it := s.items[i]
			member, tail, ok := f.match(it.x.Key)
			if !ok {
				continue
			}
			claimed = append(claimed, int32(i))
			g.addFolder(f, it.x.Key, member, tail, it.x, it.measure(), uint64(len(s.items)))
		}
	}
	row := renderRow(path, &g)
	return &model{path: path, guards: g.fields, row: row, folder: f, items: claimed, members: c.members, displaced: displaced}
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
