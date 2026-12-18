// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/pathsummary"
	"github.com/varveio/varve/internal/usage"
)

type patternObject struct {
	key  string
	size int64
}

// ownerOf is the registered path an object belongs to among paths.
func ownerOf(paths []string, key string) string {
	owner := ""
	for _, path := range paths {
		if strings.HasPrefix(key, path) && len(path) > len(owner) {
			owner = path
		}
	}
	return owner
}

// readPatterns reads objects as a build of paths does: it gives the
// objects each path owns to that path's sample, made in pieces of random
// size and merged in random order, as a build's folders merge theirs, and
// gives the objects, in key order, to the read's counts in ranges cut at
// random places. It returns figures of the paths that hold the samples,
// which the read adopts.
func readPatterns(t *testing.T, read *patternRead, paths []string, objects []patternObject, ranges int, seed uint64) usage.Figures {
	t.Helper()
	random := rand.New(rand.NewPCG(seed, 5))
	objects = slices.Clone(objects)
	slices.SortFunc(objects, func(left, right patternObject) int { return strings.Compare(left.key, right.key) })

	figures := patternFigures(paths, objects)
	if read.sample {
		pieces := map[string][]usage.FolderSample{}
		for _, object := range objects {
			owner := ownerOf(paths, object.key)
			held := pieces[owner]
			if len(held) == 0 || random.IntN(100) == 0 {
				held = append(held, read.newSample())
				pieces[owner] = held
			}
			if err := held[len(held)-1].Add([]byte(object.key), object.size); err != nil {
				t.Fatal(err)
			}
		}
		for owner, held := range pieces {
			random.Shuffle(len(held), func(i, j int) { held[i], held[j] = held[j], held[i] })
			for _, piece := range held[1:] {
				if err := held[0].Merge(piece); err != nil {
					t.Fatal(err)
				}
			}
			figure := figures.Paths[owner]
			figure.Sample = held[0]
			figures.Paths[owner] = figure
		}
	}

	var cuts []int
	for range ranges - 1 {
		cuts = append(cuts, random.IntN(len(objects)+1))
	}
	slices.Sort(cuts)
	start := 0
	for _, end := range append(cuts, len(objects)) {
		observer := read.observe()
		for _, object := range objects[start:end] {
			if err := observer.Object([]byte(object.key), object.size); err != nil {
				t.Fatal(err)
			}
		}
		start = end
	}
	if err := read.finish(); err != nil {
		t.Fatal(err)
	}
	read.adopt(figures)
	return figures
}

// patternFigures is figures of the paths whose profiles hold the files of
// each.
func patternFigures(paths []string, objects []patternObject) usage.Figures {
	figures := usage.Figures{Paths: map[string]usage.PathFigures{}}
	for _, path := range append([]string{""}, paths...) {
		var profile usage.Profile
		for _, object := range objects {
			if strings.HasPrefix(object.key, path) {
				profile.Total.Files++
				profile.Total.Bytes += object.size
			}
		}
		figures.Paths[path] = usage.PathFigures{Profile: profile}
	}
	return figures
}

func patternObjects(format string, n int) []patternObject {
	objects := make([]patternObject, n)
	for i := range objects {
		objects[i] = patternObject{fmt.Sprintf(format, i), int64(100 + i%9)}
	}
	return objects
}

// Learning the patterns of many paths on one goroutine ends when the
// context ends, with its error, and does not wait on an error it cannot
// report.
func TestPatternOutcomeEndsWhenCanceled(t *testing.T) {
	var paths []string
	var objects []patternObject
	for i := range 20 {
		path := fmt.Sprintf("p%02d/", i)
		paths = append(paths, path)
		objects = append(objects, patternObjects(path+"f-%04d.bin", 50)...)
	}
	read := newPatternRead(patternLimit(len(paths)+1), true, nil, int64(len(objects)))
	figures := readPatterns(t, read, paths, objects, 1, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() {
		_, err := read.outcome(ctx, figures, nil, nil, PatternCountsSampled, 1)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("outcome = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("outcome did not end")
	}
}

// A path's sample made in pieces, merged in any order, and counts read in
// any ranges give the patterns of one sample and one range.
func TestPatternSamplesMergeInAnyOrder(t *testing.T) {
	paths := []string{"a/", "b/"}
	objects := append(patternObjects("a/run-%05d/part.parquet", 7000), patternObjects("b/%05d.log", 3000)...)
	rules := func() map[string]*pathsummary.Rules {
		s := pathsummary.NewSampler(256)
		for _, object := range objects[:7000:7000] {
			if err := s.Add(object.key, object.size); err != nil {
				t.Fatal(err)
			}
		}
		r, err := pathsummary.Learn(context.Background(), s, "a/")
		if err != nil {
			t.Fatal(err)
		}
		return map[string]*pathsummary.Rules{"a/": r}
	}()
	outcome := func(ranges int, seed uint64) patternOutcome {
		read := newPatternRead(patternLimit(3), true, rules, int64(len(objects)))
		figures := readPatterns(t, read, paths, objects, ranges, seed)
		got, err := read.outcome(context.Background(), figures, read, rules, PatternCountsKnown, 2)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	one := outcome(1, 1)
	for _, ranges := range []int{2, 5} {
		if got := outcome(ranges, uint64(ranges)); !reflect.DeepEqual(got, one) {
			t.Fatalf("in %d ranges and other pieces, the patterns differ", ranges)
		}
	}
}

// With samples of the fewest names, as of a build of many paths, a count
// against stored rules stands while the files do not change, though rules
// learned anew differ, build after build; where the stored rules no longer
// hold the files, the new rules are kept and their estimate shown.
func TestStoredRulesAtSmallSamples(t *testing.T) {
	paths := []string{"data/"}
	now := append(patternObjects("data/run-%05d/part.parquet", 16000), patternObjects("data/misc/%x.tmp", 4000)...)
	ctx := context.Background()

	// build reads objects counting against rules and returns what it
	// stores of data/, and the rules it keeps for it.
	build := func(objects []patternObject, rules *pathsummary.Rules, seed uint64) (int, *pathsummary.Rules) {
		read := newPatternRead(patternLimitLeast, true, map[string]*pathsummary.Rules{"data/": rules}, int64(len(objects)))
		figures := readPatterns(t, read, paths, objects, 2, seed)
		got, err := read.outcome(ctx, figures, read, map[string]*pathsummary.Rules{"data/": rules}, PatternCountsKnown, 2)
		if err != nil {
			t.Fatal(err)
		}
		var kept pathsummary.Rules
		if err := json.Unmarshal(got.Rules["data/"], &kept); err != nil {
			t.Fatal(err)
		}
		var stored struct {
			Inference pathsummary.Inference `json:"inference"`
		}
		if err := json.Unmarshal(got.Patterns["data/"], &stored); err != nil {
			t.Fatal(err)
		}
		kind := patternCounted
		if stored.Inference.Estimate != nil {
			kind = patternEstimated
		}
		return kind, &kept
	}

	// Rules learned from another sample of the same files.
	learnFrom := func(objects []patternObject, every int) *pathsummary.Rules {
		s := pathsummary.NewSampler(patternLimitLeast)
		for i, object := range objects {
			if i%every == 0 {
				if err := s.Add(object.key, object.size); err != nil {
					t.Fatal(err)
				}
			}
		}
		r, err := pathsummary.Learn(ctx, s, "data/")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	rules := learnFrom(now, 3)
	for seed := range uint64(3) {
		kind, kept := build(now, rules, seed)
		if kind != patternCounted || !kept.Equal(rules) {
			t.Fatalf("build %d: kind %d, rules kept %v", seed, kind, kept.Equal(rules))
		}
	}

	old := learnFrom(patternObjects("data/old-%05d.csv", 20000), 1)
	if kind, kept := build(now, old, 9); kind != patternEstimated || kept.Equal(old) {
		t.Fatalf("after a change: kind %d, old rules kept %v", kind, kept.Equal(old))
	}
}

// keyListing is objects, in key order, read in ranges of about equal
// length, in batches of up to 1,000.
type keyListing []patternObject

func (objects keyListing) Ranges(_ context.Context, n int) ([]usage.OrderedRange, error) {
	var ranges []usage.OrderedRange
	for i := range n {
		ranges = append(ranges, keyListing(objects[i*len(objects)/n:(i+1)*len(objects)/n]))
	}
	return ranges, nil
}

func (objects keyListing) Scan(_ context.Context, fn func(usage.Batch) error) error {
	for start := 0; start < len(objects); start += 1000 {
		if err := fn(keyBatch(objects[start:min(start+1000, len(objects))])); err != nil {
			return err
		}
	}
	return nil
}

type keyBatch []patternObject

func (batch keyBatch) Len() int                  { return len(batch) }
func (batch keyBatch) Key(i int) []byte          { return []byte(batch[i].key) }
func (batch keyBatch) Size(i int) int64          { return batch[i].size }
func (keyBatch) LastModified(int) (int64, bool)  { return 0, false }
func (keyBatch) StorageClass(int) ([]byte, bool) { return nil, false }
func (keyBatch) Kind(int) ([]byte, bool)         { return nil, false }
func (keyBatch) Identity(int) usage.Identity     { return usage.Identity{} }

// The samples of the paths a build keeps hold no more than the budget,
// with at most 32 heavy files each, as the read ends and once folded into
// their subtrees, though the rule by object count keeps every level of
// deep chains of folders, many more paths than the samples were sized
// for; the patterns do not depend on the ranges.
func TestPatternSamplesStayWithinTheBudget(t *testing.T) {
	previous := patternBudget
	patternBudget = 40_000
	t.Cleanup(func() { patternBudget = previous })

	// Five branches of chains of 20 folders, 4,096 files in the deepest
	// and 1,000 in each other but the first.
	var objects []patternObject
	for branch := range 5 {
		chain := fmt.Sprintf("g%d/", branch)
		for level := 1; level < 20; level++ {
			chain += fmt.Sprintf("c%02d/", level)
			if level < 19 {
				objects = append(objects, patternObjects(chain+"f%04d.bin", 1000)...)
			}
		}
		objects = append(objects, patternObjects(chain+"f%04d.bin", 4096)...)
	}
	slices.SortFunc(objects, func(left, right patternObject) int { return strings.Compare(left.key, right.key) })
	const minimum = 4096
	// The read begins with samples sized for the root alone.
	limit := patternLimit(len(patternScopes(nil)))

	held := func(samplers []*pathsummary.Sampler) int {
		names := 0
		for _, sampler := range samplers {
			names += sampler.Retained()
		}
		return names
	}
	build := func(workers int) patternOutcome {
		read := newPatternRead(limit, true, nil, int64(len(objects)))
		request := usage.FiguresRequest{FolderMinimum: minimum, Workers: workers}
		read.request(&request)
		figures, err := usage.AnalyzeInventory(t.Context(), keyListing(objects), request)
		if err == nil {
			err = read.finish()
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(figures.Paths) != 101 {
			t.Fatalf("%d paths, want 101", len(figures.Paths))
		}
		var kept []*pathsummary.Sampler
		for _, figure := range figures.Paths {
			if sample, ok := figure.Sample.(*patternSample); ok {
				kept = append(kept, sample.sampler)
			}
		}
		if names := held(kept); names > patternBudget+32*len(kept) {
			t.Errorf("%d workers: the read ends holding %d names in %d samples", workers, names, len(kept))
		}

		read.adopt(figures)
		outcome, err := read.outcome(t.Context(), figures, nil, nil, PatternCountsSampled, 2)
		if err != nil {
			t.Fatal(err)
		}
		if names := held(slices.Collect(maps.Values(read.owners))); names > patternBudget+32*len(read.owners) {
			t.Errorf("%d workers: the folded samples hold %d names in %d", workers, names, len(read.owners))
		}
		return outcome
	}
	one := build(1)
	for _, workers := range []int{3, 8} {
		if got := build(workers); !reflect.DeepEqual(got, one) {
			t.Errorf("%d workers: the patterns differ from one range's", workers)
		}
	}
}

// A count against rules sees a child folder of the build's profile under
// its name: a folder whose every file the rules hold is covered, and no
// branch of it is left unexplained.
func TestCountedPatternsCoverTheChildFolders(t *testing.T) {
	objects := patternObjects("a/part-%04d.bin", 4097)
	learned := pathsummary.NewSampler(4096)
	for _, object := range objects {
		if err := learned.Add(object.key, object.size); err != nil {
			t.Fatal(err)
		}
	}
	root, err := pathsummary.Learn(t.Context(), learned, "")
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string]*pathsummary.Rules{"": root}

	read := newPatternRead(patternLimit(1), true, rules, int64(len(objects)))
	request := usage.FiguresRequest{Workers: 2}
	read.request(&request)
	figures, err := usage.AnalyzeInventory(t.Context(), keyListing(objects), request)
	if err == nil {
		err = read.finish()
	}
	if err != nil {
		t.Fatal(err)
	}
	read.adopt(figures)
	outcome, err := read.outcome(t.Context(), figures, read, rules, PatternCountsKnown, 2)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := pathsummary.DecodeStored(outcome.Patterns[""])
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Counted != 1 || len(summary.UncoveredBranches) != 0 {
		t.Errorf("%d counted, uncovered branches %+v; want the root counted and a/ covered", outcome.Counted, summary.UncoveredBranches)
	}
}

// Learning five more families improves the rules for the next count,
// but the same 15 slots cannot show more of these equal-size families.
func TestKnownCountCompetesWithDisplayedEstimate(t *testing.T) {
	const families, perFamily = 20, 400
	oldSample := pathsummary.NewSampler(patternLimitMost)
	current := pathsummary.NewSampler(patternLimitMost)
	for family := range families {
		for i := range perFamily {
			key := fmt.Sprintf("item%c-%05d.dat", 'a'+family, i)
			if family < pathsummary.TemplateMaxRows {
				if err := oldSample.Add(key, 1); err != nil {
					t.Fatal(err)
				}
			}
			if err := current.Add(key, 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx := t.Context()
	old, err := pathsummary.Learn(ctx, oldSample, "")
	if err != nil {
		t.Fatal(err)
	}
	count := pathsummary.Summary{
		Total:   pathsummary.Measure{Count: families * perFamily},
		Matched: pathsummary.Measure{Count: pathsummary.TemplateMaxRows * perFamily},
	}
	read := patternRead{owners: map[string]*pathsummary.Sampler{"": current}}
	result, err := read.settle(ctx, "", usage.PathFigures{}, map[string]pathsummary.Summary{"": count}, map[string]*pathsummary.Rules{"": old}, PatternCountsKnown)
	if err != nil {
		t.Fatal(err)
	}
	if result.kind != patternCounted || result.rules.Equal(old) {
		t.Fatalf("kind %v, kept old rules %v, estimate %+v; want the exact count and new rules", result.kind, result.rules.Equal(old), result.summary.Inference.Estimate)
	}
}

// A scope must not lose a whole family at the sample boundary or turn
// an estimate that could not measure it into an empty count. This family
// is unambiguous, so the keys themselves give the expected count and size.
func TestPatternCountsAcrossAnalyses(t *testing.T) {
	const limit = patternLimitLeast
	for _, tc := range []struct{ name, prefix, extra string }{
		{"ordinary", "runs/", "README"},
		{"deep", strings.Repeat("d/", pathsummary.TemplateDepthLimit-1), "README"},
		{"braces", "runs/{v1}/", "{aux}/log.txt"},
	} {
		for _, n := range []int{limit - 1, limit, limit + 1} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, n), func(t *testing.T) {
				files := patternObjects(tc.prefix+"shard/part-%05d.bin", n-1)
				var size int64
				for _, f := range files {
					size += f.size
				}
				files = append(files, patternObject{tc.prefix + tc.extra, 1})
				var rules map[string]*pathsummary.Rules
				build := func(mode PatternCounts, workers int) pathsummary.Summary {
					t.Helper()
					ctx := t.Context()
					paths := []string{tc.prefix}
					read := newPatternRead(limit, true, rules, int64(n))
					figures := readPatterns(t, read, paths, files, workers, uint64(workers))
					counted := read
					if mode == PatternCountsFresh {
						learned, err := read.learnedRules(ctx, figures, workers)
						if err != nil {
							t.Fatal(err)
						}
						rules = learned
						counted = newPatternRead(limit, false, rules, int64(n))
						readPatterns(t, counted, paths, files, workers, uint64(workers+1))
					}
					out, err := read.outcome(ctx, figures, counted, rules, mode, workers)
					if err != nil {
						t.Fatal(err)
					}
					stored := map[string]PatternRules{}
					for path, raw := range out.Rules {
						stored[path] = PatternRules{Format: pathsummary.RulesFormat, Rules: raw}
					}
					rules = storedRules(stored)
					got, err := pathsummary.DecodeStored(out.Patterns[tc.prefix])
					if err != nil {
						t.Fatal(err)
					}
					if got.Total.Count != int64(n) || got.Total.Size != size+1 {
						t.Fatalf("%s lost files or bytes: %+v", mode, got.Total)
					}
					if n <= limit {
						eligible := int64(n)
						if strings.HasPrefix(tc.extra, "{") {
							eligible--
						}
						if got.Inference.SampleSize == nil || *got.Inference.SampleSize != eligible {
							t.Errorf("%s did not learn from all %d eligible files", mode, eligible)
						}
					}
					if mode != PatternCountsSampled || n <= limit {
						if got.Inference.Estimate != nil || got.Matched.Count != int64(n-1) || got.Matched.Size != size {
							t.Errorf("%s with %d workers: matched %+v, want %d files and %d bytes", mode, workers, got.Matched, n-1, size)
						}
					}
					return got
				}

				build(PatternCountsSampled, 2)
				first := build(PatternCountsKnown, 1)
				if !reflect.DeepEqual(first, build(PatternCountsKnown, 5)) {
					t.Error("repeating a known count changed the answer")
				}
				rules = nil
				fresh := build(PatternCountsFresh, 1)
				rules = nil
				if !reflect.DeepEqual(fresh, build(PatternCountsFresh, 7)) {
					t.Error("fresh count depends on the worker split")
				}
			})
		}
	}
}

// Where some of a path's prefixed keys take part under it and some do
// not, the sample measures no rules: the count stands, and new rules
// replace the known ones only where those matched no file.
func TestKnownCountOfSomePrefixedKeys(t *testing.T) {
	const prefix = "runs/"
	sampler := pathsummary.NewSampler(patternLimitLeast)
	deep := prefix + strings.Repeat("d/", pathsummary.TemplateDepthLimit-1)
	for i := range 400 {
		for _, key := range []string{fmt.Sprintf("%sa-%03d.bin", prefix, i), fmt.Sprintf("%sb-%03d.bin", deep, i), fmt.Sprintf("%s{x}/c-%03d.bin", prefix, i)} {
			if err := sampler.Add(key, 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	other := pathsummary.NewSampler(patternLimitLeast)
	if err := other.Add(prefix+"z.txt", 1); err != nil {
		t.Fatal(err)
	}
	old, err := pathsummary.Learn(t.Context(), other, prefix)
	if err != nil {
		t.Fatal(err)
	}
	read := patternRead{owners: map[string]*pathsummary.Sampler{prefix: sampler}}
	for _, matched := range []int64{0, 1} {
		count := pathsummary.Summary{Total: pathsummary.Measure{Count: 1200}, Matched: pathsummary.Measure{Count: matched}}
		result, err := read.settle(t.Context(), prefix, usage.PathFigures{}, map[string]pathsummary.Summary{prefix: count}, map[string]*pathsummary.Rules{prefix: old}, PatternCountsKnown)
		if err != nil {
			t.Fatal(err)
		}
		if result.kind != patternCounted || result.rules.Equal(old) != (matched > 0) {
			t.Errorf("matched %d: kind %v, kept the known rules %v", matched, result.kind, result.rules.Equal(old))
		}
	}
}
