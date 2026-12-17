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

type layoutObject struct {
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

// readLayouts reads objects as a build of paths does: it gives the
// objects each path owns to that path's sample, made in pieces of random
// size and merged in random order, as a build's folders merge theirs, and
// gives the objects, in key order, to the read's counts in ranges cut at
// random places. It returns figures of the paths that hold the samples,
// which the read adopts.
func readLayouts(t *testing.T, read *layoutRead, paths []string, objects []layoutObject, ranges int, seed uint64) usage.Figures {
	t.Helper()
	random := rand.New(rand.NewPCG(seed, 5))
	objects = slices.Clone(objects)
	slices.SortFunc(objects, func(left, right layoutObject) int { return strings.Compare(left.key, right.key) })

	figures := layoutFigures(paths, objects)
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

// layoutFigures is figures of the paths whose profiles hold the files of
// each.
func layoutFigures(paths []string, objects []layoutObject) usage.Figures {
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

func layoutObjects(format string, n int) []layoutObject {
	objects := make([]layoutObject, n)
	for i := range objects {
		objects[i] = layoutObject{fmt.Sprintf(format, i), int64(100 + i%9)}
	}
	return objects
}

// Learning the layouts of many paths on one goroutine ends when the
// context ends, with its error, and does not wait on an error it cannot
// report.
func TestLayoutOutcomeEndsWhenCanceled(t *testing.T) {
	var paths []string
	var objects []layoutObject
	for i := range 20 {
		path := fmt.Sprintf("p%02d/", i)
		paths = append(paths, path)
		objects = append(objects, layoutObjects(path+"f-%04d.bin", 50)...)
	}
	read := newLayoutRead(layoutLimit(len(paths)+1), true, nil, int64(len(objects)))
	figures := readLayouts(t, read, paths, objects, 1, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() {
		_, err := read.outcome(ctx, figures, nil, nil, LayoutCountsOff, 1)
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
// any ranges give the layouts of one sample and one range.
func TestLayoutSamplesMergeInAnyOrder(t *testing.T) {
	paths := []string{"a/", "b/"}
	objects := append(layoutObjects("a/run-%05d/part.parquet", 7000), layoutObjects("b/%05d.log", 3000)...)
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
	outcome := func(ranges int, seed uint64) layoutOutcome {
		read := newLayoutRead(layoutLimit(3), true, rules, int64(len(objects)))
		figures := readLayouts(t, read, paths, objects, ranges, seed)
		got, err := read.outcome(context.Background(), figures, read, rules, LayoutCountsReuse, 2)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	one := outcome(1, 1)
	for _, ranges := range []int{2, 5} {
		if got := outcome(ranges, uint64(ranges)); !reflect.DeepEqual(got, one) {
			t.Fatalf("in %d ranges and other pieces, the layouts differ", ranges)
		}
	}
}

// With samples of 256 names, a count against stored rules stands while
// the files do not change, though rules learned anew differ, build after
// build; where the stored rules no longer hold the files, the new rules are
// kept and their estimate shown.
func TestStoredRulesAtSmallSamples(t *testing.T) {
	previous := layoutBudget
	layoutBudget = 256
	defer func() { layoutBudget = previous }()
	paths := []string{"data/"}
	now := append(layoutObjects("data/run-%05d/part.parquet", 16000), layoutObjects("data/misc/%x.tmp", 4000)...)
	ctx := context.Background()

	// build reads objects counting against rules and returns what it
	// stores of data/, and the rules it keeps for it.
	build := func(objects []layoutObject, rules *pathsummary.Rules, seed uint64) (int, *pathsummary.Rules) {
		read := newLayoutRead(layoutLimit(len(paths)+1), true, map[string]*pathsummary.Rules{"data/": rules}, int64(len(objects)))
		if read.sampleLimit() != 256 {
			t.Fatalf("limit %d", read.sampleLimit())
		}
		figures := readLayouts(t, read, paths, objects, 2, seed)
		got, err := read.outcome(ctx, figures, read, map[string]*pathsummary.Rules{"data/": rules}, LayoutCountsReuse, 2)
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
		if err := json.Unmarshal(got.Layouts["data/"], &stored); err != nil {
			t.Fatal(err)
		}
		kind := layoutCounted
		if stored.Inference.Estimate != nil {
			kind = layoutEstimated
		}
		return kind, &kept
	}

	// Rules learned from another sample of the same files.
	learnFrom := func(objects []layoutObject, every int) *pathsummary.Rules {
		s := pathsummary.NewSampler(256)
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
		if kind != layoutCounted || !kept.Equal(rules) {
			t.Fatalf("build %d: kind %d, rules kept %v", seed, kind, kept.Equal(rules))
		}
	}

	old := learnFrom(layoutObjects("data/old-%05d.csv", 20000), 1)
	if kind, kept := build(now, old, 9); kind != layoutEstimated || kept.Equal(old) {
		t.Fatalf("after a change: kind %d, old rules kept %v", kind, kept.Equal(old))
	}
}

// keyListing is objects, in key order, read in ranges of about equal
// length, in batches of up to 1,000.
type keyListing []layoutObject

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

type keyBatch []layoutObject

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
// for; the layouts do not depend on the ranges.
func TestLayoutSamplesStayWithinTheBudget(t *testing.T) {
	previous := layoutBudget
	layoutBudget = 40_000
	defer func() { layoutBudget = previous }()

	// Five branches of chains of 20 folders, 4,096 files in the deepest
	// and 1,000 in each other but the first.
	var objects []layoutObject
	for branch := range 5 {
		chain := fmt.Sprintf("g%d/", branch)
		for level := 1; level < 20; level++ {
			chain += fmt.Sprintf("c%02d/", level)
			if level < 19 {
				objects = append(objects, layoutObjects(chain+"f%04d.bin", 1000)...)
			}
		}
		objects = append(objects, layoutObjects(chain+"f%04d.bin", 4096)...)
	}
	slices.SortFunc(objects, func(left, right layoutObject) int { return strings.Compare(left.key, right.key) })
	const minimum = 4096
	// The read begins with samples sized for the root alone.
	limit := layoutLimit(len(layoutScopes(nil)))

	held := func(samplers []*pathsummary.Sampler) int {
		names := 0
		for _, sampler := range samplers {
			names += sampler.Retained()
		}
		return names
	}
	build := func(workers int) (layoutOutcome, int) {
		read := newLayoutRead(limit, true, nil, int64(len(objects)))
		request := usage.FiguresRequest{FolderMinimum: minimum, Workers: workers}
		read.request(&request)
		figures, err := usage.BuildFigures(t.Context(), keyListing(objects), request)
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
			if sample, ok := figure.Sample.(*layoutSample); ok {
				kept = append(kept, sample.sampler)
			}
		}
		if names := held(kept); names > layoutBudget+32*len(kept) {
			t.Errorf("%d workers: the read ends holding %d names in %d samples", workers, names, len(kept))
		}

		read.adopt(figures)
		outcome, err := read.outcome(t.Context(), figures, nil, nil, LayoutCountsOff, 2)
		if err != nil {
			t.Fatal(err)
		}
		if names := held(slices.Collect(maps.Values(read.owners))); names > layoutBudget+32*len(read.owners) {
			t.Errorf("%d workers: the folded samples hold %d names in %d", workers, names, len(read.owners))
		}
		return outcome, read.sampleLimit()
	}
	one, oneLimit := build(1)
	for _, workers := range []int{3, 8} {
		if got, gotLimit := build(workers); gotLimit != oneLimit || !reflect.DeepEqual(got, one) {
			t.Errorf("%d workers: limit %d, layouts differ from one range's, of limit %d", workers, gotLimit, oneLimit)
		}
	}
	if oneLimit > layoutLimit(101) {
		t.Errorf("samples of %d names for 101 paths", oneLimit)
	}
}

// A count against rules sees a child folder of the build's profile under
// its name: a folder whose every file the rules hold is covered, and no
// branch of it is left unexplained.
func TestCountedLayoutsCoverTheChildFolders(t *testing.T) {
	objects := layoutObjects("a/part-%04d.bin", 4097)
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

	read := newLayoutRead(layoutLimit(1), true, rules, int64(len(objects)))
	request := usage.FiguresRequest{Workers: 2}
	read.request(&request)
	figures, err := usage.BuildFigures(t.Context(), keyListing(objects), request)
	if err == nil {
		err = read.finish()
	}
	if err != nil {
		t.Fatal(err)
	}
	read.adopt(figures)
	outcome, err := read.outcome(t.Context(), figures, read, rules, LayoutCountsReuse, 2)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := pathsummary.DecodeStored(outcome.Layouts[""])
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Counted != 1 || len(summary.UncoveredBranches) != 0 {
		t.Errorf("%d counted, uncovered branches %+v; want the root counted and a/ covered", outcome.Counted, summary.UncoveredBranches)
	}
}
