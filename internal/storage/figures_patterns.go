// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/varveio/varve/internal/pathsummary"
	"github.com/varveio/varve/internal/usage"
)

// PatternCounts says which patterns a build counts exactly against rules,
// beside sampling the names of every path's subtree.
type PatternCounts string

const (
	// PatternCountsSampled counts against no rules: a path whose files do not
	// all fit its sample has an estimate.
	PatternCountsSampled PatternCounts = "sampled"
	// PatternCountsKnown counts, in the build's one read, the files of the
	// paths a build counts (patternCountable) against the rules an earlier
	// build stored for them.
	PatternCountsKnown PatternCounts = "known"
	// PatternCountsFresh learns the rules in the first read and counts
	// those paths' files against them in a second, which a build that
	// registers by object count shares when it reads twice anyway.
	PatternCountsFresh PatternCounts = "fresh"
)

// patternBudget bounds the names that the samples of every path hold once
// folded, each about 92 bytes besides its key (pathsummary.Sampler):
// 4,000,000 of 100 bytes are about 0.8 GB. A read sizes each sample for
// the paths it counts for, lowers the limit as it keeps more
// (patternRead.keep), and cuts every sample down to the paths the build
// leaves (patternRead.adopt), so that a build that registers nothing new
// samples as one that knew its paths. A test lowers it.
var patternBudget = 4_000_000

const (
	// patternLimitLeast and patternLimitMost bound a path's sample: past
	// patternBudget / 256 scopes, 15,625, the budget gives way.
	patternLimitLeast = 256
	patternLimitMost  = 4096

	// patternCoverageGain is the least gain in the share of a path's files
	// that tells rules learned now from those stored (settle); a larger
	// one holds where the sample is small: three standard errors of a
	// share near a half.
	patternCoverageGain = 0.02
)

// coverageMargin is how much more of a path's files one set of rules must
// be estimated to hold than another, from a sample of uniform names, for
// the difference to be more than the sample's own error.
func coverageMargin(uniform int) float64 {
	if uniform == 0 {
		// Every eligible name was counted, so there is no sampling error.
		return patternCoverageGain
	}
	return max(patternCoverageGain, 3*0.5/math.Sqrt(float64(uniform)))
}

// patternLimit is the names each path's sample holds in a build of scopes
// paths, the root included.
func patternLimit(scopes int) int {
	return min(max(patternBudget/max(scopes, 1), patternLimitLeast), patternLimitMost)
}

// patternRead samples, and counts against rules, the objects of one read of
// a build. A build gives each folder open where it reads a sample of its
// own (sample), adds it to the folder above when that folder is not kept,
// and gives a path kept the sample of its own objects
// (usage.PathFigures.Sample), whatever the ranges. Each range counts the
// objects of the root and of each folder rules are given for against
// them, by their keys (observe), and folds its counts into the paths'.
//
// While it reads, the samples of the paths the build has kept hold at most
// patternBudget names, or 256 for each of them where they are more than
// patternBudget / 256, and up to 32 heavy files each besides; each folder
// open on a range's stack, or left at a range's edge, holds one more
// sample, of at most the limit the read began with and 32 heavy files.
type patternRead struct {
	sample bool
	counts map[string]*pathsummary.Count

	// limit is the most names a sample holds: it only falls, and a sample
	// is cut down to it when next added to (patternSample) or when kept.
	limit atomic.Int64

	mu    sync.Mutex
	lanes []*patternLane
	// kept are the samples the build has kept so far.
	kept []*pathsummary.Sampler

	// owners are each path's sample once the build kept it (adopt); with
	// folded, of its whole subtree.
	owners map[string]*pathsummary.Sampler
	folded bool
}

// newPatternRead prepares a read whose samples hold limit names, with
// sample, and that counts the objects of the root and of each folder that
// rules has some for, of a listing of at most files objects.
func newPatternRead(limit int, sample bool, rules map[string]*pathsummary.Rules, files int64) *patternRead {
	read := &patternRead{sample: sample, counts: map[string]*pathsummary.Count{}}
	read.limit.Store(int64(limit))
	for path, r := range rules {
		if r != nil && (path == "" || strings.HasSuffix(path, "/")) {
			read.counts[path] = r.Count(files)
		}
	}
	return read
}

// request sets in a figures request the read's samples and counts.
func (read *patternRead) request(request *usage.FiguresRequest) {
	request.Sample, request.Observe = nil, nil
	if read.sample {
		request.Sample = read.newSample
	}
	if len(read.counts) > 0 {
		request.Observe = read.observe
	}
}

// sampleLimit is the most names a sample of the read holds now.
func (read *patternRead) sampleLimit() int {
	return int(read.limit.Load())
}

// keep counts a sample the build kept, and lowers the limit of every
// sample where the samples kept would hold more than patternBudget names:
// to the limit for twice the samples kept, so that it falls a few times at
// most, each time cutting down the samples kept. The limit depends only on
// how many samples were kept, not on their order, and a sample cut down
// holds what one of the lower limit would have (pathsummary.Sampler.Reduce),
// so the read's samples do not depend on its ranges.
func (read *patternRead) keep(sampler *pathsummary.Sampler) {
	read.mu.Lock()
	defer read.mu.Unlock()
	read.kept = append(read.kept, sampler)
	limit := read.sampleLimit()
	if len(read.kept)*limit > patternBudget && limit > patternLimitLeast {
		limit = min(limit, patternLimit(2*len(read.kept)))
		read.limit.Store(int64(limit))
		for _, kept := range read.kept {
			kept.Reduce(limit)
		}
		return
	}
	sampler.Reduce(limit)
}

// patternSample is a folder's sample of a build (usage.FolderSample).
type patternSample struct {
	read    *patternRead
	sampler *pathsummary.Sampler
}

func (read *patternRead) newSample() usage.FolderSample {
	return &patternSample{read: read, sampler: pathsummary.NewSampler(read.sampleLimit())}
}

func (sample *patternSample) Add(key []byte, size int64) error {
	sample.sampler.Reduce(sample.read.sampleLimit())
	// The sampler copies what it keeps of a key.
	return sample.sampler.Add(unsafe.String(unsafe.SliceData(key), len(key)), size)
}

// Merge takes in other, the two cut down to the read's limit.
func (sample *patternSample) Merge(other usage.FolderSample) error {
	sample.sampler.Reduce(sample.read.sampleLimit())
	return sample.sampler.Merge(other.(*patternSample).sampler)
}

func (sample *patternSample) Kept() {
	sample.read.keep(sample.sampler)
}

// patternScopes is paths with the root, sorted and without repeats.
func patternScopes(paths []string) []string {
	scopes := append([]string{""}, paths...)
	slices.Sort(scopes)
	return slices.Compact(scopes)
}

// patternLeaf reports whether no path of the sorted scopes lies below path,
// so that path owns every object of its subtree.
func patternLeaf(scopes []string, path string) bool {
	i, _ := slices.BinarySearch(scopes, path)
	return i+1 >= len(scopes) || !strings.HasPrefix(scopes[i+1], path)
}

// patternCountable reports whether a build counts the files of path, which
// holds files objects, against rules: the root, a folder with no
// registered path below it, and a folder of more than ScanFileLimit
// objects, which a summary does not read on request.
func patternCountable(scopes []string, path string, files int64) bool {
	return path == "" || strings.HasSuffix(path, "/") && (patternLeaf(scopes, path) || files > ScanFileLimit)
}

// patternParent is the nearest registered path above path, the root above
// every other.
func patternParent(registered map[string]bool, path string) string {
	for end := strings.LastIndexByte(strings.TrimSuffix(path, "/"), '/') + 1; end > 0; end = strings.LastIndexByte(path[:end-1], '/') + 1 {
		if registered[path[:end]] {
			return path[:end]
		}
	}
	return ""
}

// observe gives one range of the read its observer.
func (read *patternRead) observe() usage.FiguresObserver {
	lane := &patternLane{read: read}
	read.mu.Lock()
	read.lanes = append(read.lanes, lane)
	read.mu.Unlock()
	return lane
}

// patternLane is one range's counts: of the folders with rules that hold
// its key, the root first, those it is counting now, and the folder of the
// last key, once it has one.
type patternLane struct {
	read    *patternRead
	dir     []byte
	started bool
	active  []patternCount
}

// patternCount is one folder's count of a range.
type patternCount struct {
	path string
	lane *pathsummary.CountLane
}

// Object counts an object against the rules of every folder with rules
// that holds its key. A range's keys come in order, so a folder's keys
// come together: the counts of the folders the keys leave are folded into
// the paths', and those of the folders they enter are begun.
func (lane *patternLane) Object(key []byte, size int64) error {
	dir := key[:bytes.LastIndexByte(key, '/')+1]
	if !lane.started || !bytes.Equal(dir, lane.dir) {
		if err := lane.enter(dir); err != nil {
			return err
		}
	}
	name := unsafe.String(unsafe.SliceData(key), len(key))
	for _, count := range lane.active {
		if err := count.lane.Add(name, size); err != nil {
			return err
		}
	}
	return nil
}

// enter makes dir the lane's folder: it folds the counts of the folders
// that do not hold dir, and begins those of the folders that hold dir and
// not the last folder, the root on the first key.
func (lane *patternLane) enter(dir []byte) error {
	shared := -1
	if lane.started {
		shared = 0
		for at, char := range dir[:min(len(dir), len(lane.dir))] {
			if char != lane.dir[at] {
				break
			}
			if char == '/' {
				shared = at + 1
			}
		}
	}
	kept := 0
	for kept < len(lane.active) && len(lane.active[kept].path) <= shared {
		kept++
	}
	if err := lane.fold(kept); err != nil {
		return err
	}
	begin := func(path string) {
		if count := lane.read.counts[path]; count != nil {
			lane.active = append(lane.active, patternCount{path: path, lane: count.Lane()})
		}
	}
	if shared < 0 {
		begin("")
	}
	for at := max(shared, 0); at < len(dir); {
		at += bytes.IndexByte(dir[at:], '/') + 1
		begin(string(dir[:at]))
	}
	lane.dir, lane.started = append(lane.dir[:0], dir...), true
	return nil
}

// fold folds the lane's counts from index from on into the paths'.
func (lane *patternLane) fold(from int) error {
	for _, count := range lane.active[from:] {
		if err := lane.read.counts[count.path].Fold(count.lane); err != nil {
			return err
		}
	}
	lane.active = lane.active[:from]
	return nil
}

// finish folds every range's counts into the paths'.
func (read *patternRead) finish() error {
	for _, lane := range read.lanes {
		if err := lane.fold(0); err != nil {
			return err
		}
	}
	return nil
}

// adopt takes the samples of the paths the build left, a path with no own
// object taking an empty one, each cut down to the limit for as many
// paths (patternLimit), so that once folded into their subtrees (fold) they
// hold at most patternBudget names, or 256 each where the paths are more
// than patternBudget / 256, and 32 heavy files each.
func (read *patternRead) adopt(figures usage.Figures) {
	paths := slices.Collect(maps.Keys(figures.Paths))
	limit := min(read.sampleLimit(), patternLimit(len(patternScopes(paths))))
	read.limit.Store(int64(limit))
	read.mu.Lock()
	read.kept = nil
	read.mu.Unlock()
	read.owners = make(map[string]*pathsummary.Sampler, len(figures.Paths))
	for path, figure := range figures.Paths {
		if sample, ok := figure.Sample.(*patternSample); ok {
			sample.sampler.Reduce(limit)
			read.owners[path] = sample.sampler
		} else {
			read.owners[path] = pathsummary.NewSampler(limit)
		}
	}
	read.folded = false
}

// patternOutcome is what a build stores of patterns: each path's summary and
// the rules to keep, and how many summaries are counted from a sample
// that held every file, counted against rules, and estimated, and how many
// of the estimates are of paths it would have counted but had no rules
// for yet.
type patternOutcome struct {
	Patterns  map[string][]byte
	Rules     map[string][]byte
	Sampled   int
	Counted   int
	Estimated int
	Uncounted int
}

// patternScope is one path's result.
type patternScope struct {
	path      string
	summary   pathsummary.Summary
	rules     *pathsummary.Rules
	kind      int
	uncounted bool
}

const (
	patternSampled = iota
	patternCounted
	patternEstimated
)

// forEach calls fn for 0 to n-1 on workers goroutines, and returns the
// first error, after which, or after the context ends, it calls fn no more.
func forEach(ctx context.Context, n, workers int, fn func(ctx context.Context, i int) error) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var once sync.Once
	var first error
	work := make(chan int)
	var group sync.WaitGroup
	for range max(workers, 1) {
		group.Go(func() {
			for i := range work {
				if ctx.Err() != nil {
					continue
				}
				if err := fn(ctx, i); err != nil {
					once.Do(func() { first = err; stop() })
				}
			}
		})
	}
dispatch:
	for i := range n {
		select {
		case work <- i:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(work)
	group.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}

// fold folds each owner's samples into the registered path above it, the
// deepest first, once, so that each holds its whole subtree.
func (read *patternRead) fold(paths []string) error {
	if read.folded {
		return nil
	}
	registered := map[string]bool{}
	for _, path := range paths {
		registered[path] = true
	}
	deepest := slices.Clone(paths)
	// A path is longer than every path above it.
	slices.SortFunc(deepest, func(a, b string) int { return len(b) - len(a) })
	for _, path := range deepest {
		if path == "" {
			continue
		}
		if err := read.owners[patternParent(registered, path)].Merge(read.owners[path]); err != nil {
			return err
		}
	}
	read.folded = true
	return nil
}

// patternScopeFigures is the figures a count takes from the build's
// profile of the path: its files, those directly in it and its immediate
// folders, of which the profile names the 256 with the most bytes, each
// by its name, which ends in "/" as a usage report's folder labels do.
func patternScopeFigures(profile usage.Profile) pathsummary.ScopeFigures {
	measure := func(count usage.ProfileCount) pathsummary.Measure {
		return pathsummary.Measure{Count: count.Files, Size: count.Bytes, Unsized: count.UnsizedFiles}
	}
	scope := pathsummary.ScopeFigures{Total: measure(profile.Total.ProfileCount), Direct: measure(profile.Direct.ProfileCount)}
	for _, child := range profile.Children.Top {
		scope.Children = append(scope.Children, usage.Folder{
			Group: usage.Group{Label: child.Key(), Measure: usage.Measure{Objects: child.Files, Bytes: child.Bytes, Unsized: child.UnsizedFiles}},
			Exact: child.Exact,
		})
	}
	return scope
}

// outcome folds the read's samples into each path's whole subtree, learns
// and summarizes every folder and the root on workers goroutines, and
// settles each against the counts of counted, a read that counted
// against countedRules (which may be read itself; settle says which is
// shown). A count is summarized with its path's figures and then let go.
func (read *patternRead) outcome(ctx context.Context, figures usage.Figures, counted *patternRead, countedRules map[string]*pathsummary.Rules, mode PatternCounts, workers int) (patternOutcome, error) {
	paths := make([]string, 0, len(figures.Paths))
	for path := range figures.Paths {
		paths = append(paths, path)
	}
	for path := range read.owners {
		if _, ok := figures.Paths[path]; !ok {
			return patternOutcome{}, errors.New("storage: the samples are of other paths than the figures")
		}
	}
	if err := read.fold(paths); err != nil {
		return patternOutcome{}, err
	}

	counts := map[string]pathsummary.Summary{}
	if counted != nil {
		scopes := patternScopes(paths)
		for path, count := range counted.counts {
			// A count is of every file under its folder, the files of the
			// paths below it included.
			if figure, ok := figures.Paths[path]; ok && patternCountable(scopes, path, figure.Profile.Total.Files) {
				summary, err := count.Summary(ctx, patternScopeFigures(figure.Profile))
				if err != nil {
					return patternOutcome{}, err
				}
				counts[path] = summary
			}
			delete(counted.counts, path)
		}
	}

	// A registration of an object's key is no folder: it has no patterns.
	scopes := patternScopes(paths)
	paths = slices.DeleteFunc(slices.Clone(scopes), func(path string) bool { return path != "" && !strings.HasSuffix(path, "/") })
	results := make([]patternScope, len(paths))
	err := forEach(ctx, len(paths), workers, func(ctx context.Context, i int) error {
		result, err := read.settle(ctx, paths[i], figures.Paths[paths[i]], counts, countedRules, mode)
		if err == nil {
			files := figures.Paths[paths[i]].Profile.Total.Files
			result.uncounted = mode != PatternCountsSampled && result.kind == patternEstimated && patternCountable(scopes, paths[i], files) && countedRules[paths[i]] == nil
		}
		results[i] = result
		return err
	})
	if err != nil {
		return patternOutcome{}, err
	}

	outcome := patternOutcome{Patterns: map[string][]byte{}, Rules: map[string][]byte{}}
	for _, result := range results {
		encoded, err := pathsummary.EncodeStored(result.summary)
		if err != nil {
			return patternOutcome{}, err
		}
		outcome.Patterns[result.path] = encoded
		if result.rules != nil {
			if outcome.Rules[result.path], err = json.Marshal(result.rules); err != nil {
				return patternOutcome{}, err
			}
		}
		switch result.kind {
		case patternSampled:
			outcome.Sampled++
		case patternCounted:
			outcome.Counted++
		default:
			outcome.Estimated++
		}
		if result.uncounted {
			outcome.Uncounted++
		}
	}
	return outcome, nil
}

// settle summarizes one path from its sample, or from its count against
// rules. A count is exact and is shown, but where the build counted
// against stored rules and the rules learned now, measured on the same
// sample (pathsummary.Rules.Coverage), hold more of the files by more than
// the sample's error (coverageMargin): then the new rules are kept for the
// next count, and the estimate shown in place of the count only where the
// count's own unmatched files are the reason, the new rules being
// estimated to hold more than the count does by that margin too.
func (read *patternRead) settle(ctx context.Context, path string, figures usage.PathFigures, counts map[string]pathsummary.Summary, countedRules map[string]*pathsummary.Rules, mode PatternCounts) (patternScope, error) {
	sampler := read.owners[path]
	count, counted := counts[path]
	old := countedRules[path]
	canEstimate := sampler.CanEstimate(path)
	keep := patternScope{path: path, summary: count, rules: old, kind: patternCounted}
	if counted && (mode == PatternCountsFresh || !canEstimate) {
		// Fresh rules already saw this sample. If a mixed prefix
		// prevents measuring new rules, keep the count and retrain
		// only when the stored rules matched nothing.
		if mode != PatternCountsFresh && count.Matched.Count == 0 {
			rules, err := pathsummary.LearnForCount(ctx, sampler, path)
			if err != nil {
				return patternScope{}, err
			}
			keep.rules = rules
		}
		return keep, nil
	}
	rules, err := pathsummary.Learn(ctx, sampler, path)
	if err != nil {
		return patternScope{}, err
	}
	summary, err := rules.Summarize(ctx, sampler)
	if err != nil {
		return patternScope{}, err
	}
	if summary.Inference.Estimate == nil {
		return patternScope{path: path, summary: summary, kind: patternSampled}, nil
	}
	if !canEstimate {
		// A later count can test each name after stripping the prefix.
		// Save its rules even when the estimate had to omit those names.
		rules, err = pathsummary.LearnForCount(ctx, sampler, path)
		if err != nil {
			return patternScope{}, err
		}
	}
	if counted {
		if rules.Equal(old) {
			return keep, nil
		}
		gained, uniform, err := rules.Coverage(ctx, sampler)
		if err != nil {
			return patternScope{}, err
		}
		held, _, err := old.Coverage(ctx, sampler)
		if err != nil {
			return patternScope{}, err
		}
		margin := coverageMargin(uniform)
		if gained-held <= margin {
			return keep, nil
		}
		covered := 0.0
		if count.Total.Count > 0 {
			covered = float64(count.Matched.Count) / float64(count.Total.Count)
		}
		// Only the displayed file-name rows could replace the exact answer.
		if summary.Inference.Estimate.Covered-covered <= margin {
			// The count stands; the next build counts the new rules.
			keep.rules = rules
			return keep, nil
		}
	}
	direct := figures.Profile.Direct
	summary.Direct = pathsummary.Measure{Count: direct.Files, Size: direct.Bytes, Unsized: direct.UnsizedFiles}
	return patternScope{path: path, summary: summary, rules: rules, kind: patternEstimated}, nil
}

// learnedRules learns, from the read's samples of the paths of figures,
// the rules a second read counts against: those of each path a build
// counts (patternCountable) whose sample may not hold every file. It folds
// the read's samples.
func (read *patternRead) learnedRules(ctx context.Context, figures usage.Figures, workers int) (map[string]*pathsummary.Rules, error) {
	scopes := patternScopes(slices.Collect(maps.Keys(figures.Paths)))
	if err := read.fold(scopes); err != nil {
		return nil, err
	}
	var learn []string
	for _, path := range scopes {
		if sampler, ok := read.owners[path]; ok && patternCountable(scopes, path, figures.Paths[path].Profile.Total.Files) && !sampler.Complete() {
			learn = append(learn, path)
		}
	}
	learned := make([]*pathsummary.Rules, len(learn))
	err := forEach(ctx, len(learn), workers, func(ctx context.Context, i int) error {
		var err error
		learned[i], err = pathsummary.LearnForCount(ctx, read.owners[learn[i]], learn[i])
		return err
	})
	if err != nil {
		return nil, err
	}
	rules := make(map[string]*pathsummary.Rules, len(learn))
	for i, path := range learn {
		rules[path] = learned[i]
	}
	return rules, nil
}

// storedRules loads the rules stored for a storage's paths, leaving out
// those of another format or that do not load.
func storedRules(stored map[string]PatternRules) map[string]*pathsummary.Rules {
	rules := map[string]*pathsummary.Rules{}
	for path, row := range stored {
		if row.Format != pathsummary.RulesFormat {
			continue
		}
		var r pathsummary.Rules
		if json.Unmarshal(row.Rules, &r) == nil {
			rules[path] = &r
		}
	}
	return rules
}
