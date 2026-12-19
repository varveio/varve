// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/usage"
)

// everything encodes a summary with the figures its JSON leaves out.
func everything(t *testing.T, s Summary) string {
	t.Helper()
	data, err := json.Marshal(struct {
		S                       Summary
		Direct, Matched, Others Measure
		DirectUnsized, Entries  int64
		Omitted                 []Row
		Hidden                  []*Predicate
	}{s, s.Direct, s.Matched, s.Others, s.Direct.Unsized, s.EntriesRead, s.Omitted, s.hidden})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// scopeOf is the figures of the scope prefix of files, as a figures build
// gives them to a count.
func scopeOf(t *testing.T, files []file, prefix string) ScopeFigures {
	t.Helper()
	tally := usage.NewTally()
	for _, f := range files {
		if key, ok := strings.CutPrefix(f.key, prefix); ok {
			if err := tally.AddObject([]byte(key), f.size); err != nil {
				t.Fatal(err)
			}
		}
	}
	figures := tally.Result()
	return ScopeFigures{
		Total:    measured(figures.Total, false),
		Direct:   measured(usage.BucketDirect(figures.Direct, figures.Children), false),
		Children: figures.Children,
	}
}

// countOnLanes counts files, in key order, against rules on lanes lanes at
// once, each batch of up to 50 files going to a lane drawn at random.
func countOnLanes(t *testing.T, rules *Rules, files []file, lanes int, seed uint64) Summary {
	t.Helper()
	count := rules.Count(int64(len(files)))
	random := rand.New(rand.NewPCG(seed, 3))
	batches := make([][][]file, lanes)
	for start := 0; start < len(files); {
		end := min(len(files), start+1+random.IntN(50))
		i := random.IntN(lanes)
		batches[i] = append(batches[i], files[start:end])
		start = end
	}
	// A lane folds after each batch, a fresh one taking its place, or
	// at the end, as the seed draws.
	var wg sync.WaitGroup
	for i, mine := range batches {
		folds := (uint64(i)+seed)%2 == 1
		wg.Go(func() {
			lane := count.Lane()
			for _, batch := range mine {
				for _, f := range batch {
					if err := lane.Add(f.key, f.size); err != nil {
						t.Error(err)
						return
					}
				}
				if folds {
					if err := count.Fold(lane); err != nil {
						t.Error(err)
						return
					}
					lane = count.Lane()
				}
			}
		})
	}
	wg.Wait()
	summary, err := count.Summary(context.Background(), scopeOf(t, files, rules.prefix))
	if err != nil {
		t.Fatal(err)
	}
	return summary
}

// A count on lanes, of any number and with the files dealt among them in
// batches at random, is the count of one lane in key order: on the pinned
// inventories, a scope below the root with awkward keys, and rules with
// repeated folders.
func TestCountOnLanesIsRecount(t *testing.T) {
	type scope struct {
		name, prefix string
		files        []file
	}
	var scopes []scope
	for _, name := range []string{"1000G_2504_high_coverage", "data", "release", "bids", "cmip6"} {
		files, prefixes := pinnedFiles(t, name)
		for _, prefix := range prefixes {
			if strings.Count(prefix, "/") <= 1 {
				scopes = append(scopes, scope{name, prefix, files})
			}
		}
	}
	prefix, awkward := awkwardScope()
	scopes = append(scopes, scope{"awkward", prefix, awkward})
	var sarek, samples []file
	for _, x := range sarekReports() {
		sarek = append(sarek, file{x.Key, x.Size})
	}
	for _, name := range []string{"amber", "basil", "cedar", "delta", "ember", "fjord"} {
		samples = append(samples, file{name + "/aligned.bam", 9000})
		for j, r := range qcReport(30) {
			samples = append(samples, file{name + "/qc/" + r, int64(700 + j)})
		}
	}
	scopes = append(scopes, scope{"sarek", "", sortedFiles(sarek)}, scope{"samples", "", sortedFiles(samples)})
	for _, f := range layoutFixtures {
		scopes = append(scopes, scope{"layout " + f.name, "", fixtureFiles(t, f.name)})
	}

	ctx := context.Background()
	for _, sc := range scopes {
		var files []file
		for _, f := range sc.files {
			if strings.HasPrefix(f.key, sc.prefix) {
				files = append(files, f)
			}
		}
		for _, limit := range []int{512, InferenceSampleK} {
			s := NewSampler(limit)
			feed(t, s, files)
			rules, err := Learn(ctx, s, sc.prefix)
			if err != nil {
				t.Fatal(err)
			}
			one, err := rules.Recount(ctx, func(add func(string, int64) error) error {
				for _, f := range files {
					if err := add(f.key, f.size); err != nil {
						return err
					}
				}
				return nil
			}, int64(len(files)))
			if err != nil {
				t.Fatal(err)
			}
			want := everything(t, one)
			for seed, lanes := range []int{1, 2, 3, 5, 8} {
				if got := everything(t, countOnLanes(t, rules, files, lanes, uint64(seed))); got != want {
					t.Fatalf("%s:%s at %d on %d lanes:\n%s\n%s", sc.name, sc.prefix, limit, lanes, got, want)
				}
			}
		}
	}
}

// Rules learned on the first 5,000 of a range of files count the grown
// range of 10,000 as Compute does, on one lane and on several: the bound
// of a count is the files of the listing counted, not those the rules were
// learned from, which would prove a gap in a continuous range.
func TestCountOfAGrownListing(t *testing.T) {
	var grown []file
	for i := range 10000 {
		grown = append(grown, file{fmt.Sprintf("runs/part-%06d.csv", i), 100})
	}
	s := NewSampler(InferenceSampleK)
	feed(t, s, grown[:5000])
	rules, err := Learn(context.Background(), s, "runs/")
	if err != nil {
		t.Fatal(err)
	}
	counted, err := Compute(context.Background(), scopeScan(grown, "runs/"))
	if err != nil {
		t.Fatal(err)
	}
	if got := counted.Top[0].Fields[0].Statistics.Range; got != "complete" {
		t.Fatalf("Compute says the range is %s", got)
	}
	// What the rows learned from 5,000 names say of how they were learned
	// differs; every figure is the same.
	same := func(s Summary) string {
		s.Inference.SampleSize, s.Distinct = nil, 0
		return everything(t, s)
	}
	for seed, lanes := range []int{1, 4} {
		if got := countOnLanes(t, rules, grown, lanes, uint64(seed)); same(got) != same(counted) {
			t.Fatalf("on %d lanes:\n%s\n%s", lanes, same(got), same(counted))
		}
	}
}

// A count keeps the files of each row under the first 4,096 immediate
// folders by name and no more, whatever the folders of the scope: the
// summary says its folders are capped, names the first 32, and hints at no
// branch it kept no routes of, here the large folder past the others.
func TestCountKeepsFoldersBounded(t *testing.T) {
	var files []file
	for i := range countedFolders + 1000 {
		files = append(files, file{fmt.Sprintf("item-%05d/data.bin", i), 10})
	}
	files = append(files, file{"zz-big/one.iso", 1 << 30})
	s := NewSampler(InferenceSampleK)
	feed(t, s, files)
	rules, err := Learn(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	count := rules.Count(int64(len(files)))
	lane := count.Lane()
	for _, f := range files {
		if err := lane.Add(f.key, f.size); err != nil {
			t.Fatal(err)
		}
	}
	if len(lane.state.matched) != countedFolders {
		t.Fatalf("a lane keeps %d folders", len(lane.state.matched))
	}
	summary, err := count.Summary(context.Background(), scopeOf(t, files, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !summary.FoldersCapped || len(summary.Folders) != folderCap || len(summary.UncoveredBranches) != 0 {
		t.Fatalf("capped %v, %d folders, branches %v", summary.FoldersCapped, len(summary.Folders), summary.UncoveredBranches)
	}
}

// A count of a scope of more immediate folders than a summary names, far
// fewer than it keeps, says its folders are capped and names the first
// 32, as a read does: the cap is of the folders named.
func TestCountCapsTheFoldersItNames(t *testing.T) {
	var files []file
	for i := range folderCap + 1 {
		files = append(files, file{fmt.Sprintf("item-%05d/data.bin", i), 10})
	}
	s := NewSampler(InferenceSampleK)
	feed(t, s, files)
	rules, err := Learn(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	count := rules.Count(int64(len(files)))
	lane := count.Lane()
	for _, f := range files {
		if err := lane.Add(f.key, f.size); err != nil {
			t.Fatal(err)
		}
	}
	summary, err := count.Summary(context.Background(), scopeOf(t, files, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !summary.FoldersCapped || len(summary.Folders) != folderCap || summary.Total.Count != int64(len(files)) {
		t.Fatalf("capped %v, %d folders, %d files", summary.FoldersCapped, len(summary.Folders), summary.Total.Count)
	}
}

// manyFolders is a scope of more immediate folders than a count keeps,
// each holding files files, in key order.
func manyFolders(folders, files int) []file {
	var many []file
	for i := range folders {
		for j := range files {
			many = append(many, file{fmt.Sprintf("item-%05d/part-%d.bin", i, j), int64(10 + j)})
		}
	}
	return many
}

// A count of a scope of more immediate folders than it keeps keeps the
// first 4,096 by name, on one lane and on several, and gives the same
// summary however its files are dealt among the lanes.
func TestCountKeepsTheFirstFoldersOnAnyLanes(t *testing.T) {
	files := manyFolders(countedFolders+1000, 3)
	s := NewSampler(InferenceSampleK)
	feed(t, s, files)
	rules, err := Learn(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}

	count := rules.Count(int64(len(files)))
	lane := count.Lane()
	for _, f := range files {
		if err := lane.Add(f.key, f.size); err != nil {
			t.Fatal(err)
		}
	}
	for i := range countedFolders + 1000 {
		name := fmt.Sprintf("item-%05d", i)
		if _, kept := lane.state.matched[name]; kept != (i < countedFolders) {
			t.Fatalf("a lane keeps %s: %v", name, kept)
		}
	}
	one, err := count.Summary(context.Background(), scopeOf(t, files, ""))
	if err != nil {
		t.Fatal(err)
	}
	want := everything(t, one)
	for seed, lanes := range []int{2, 3, 5, 8} {
		if got := everything(t, countOnLanes(t, rules, files, lanes, uint64(seed))); got != want {
			t.Fatalf("on %d lanes:\n%s\n%s", lanes, got, want)
		}
	}
}

// BenchmarkCountManyFolders counts, on one lane in key order, a scope of
// twice as many immediate folders as a count keeps, four files each.
func BenchmarkCountManyFolders(b *testing.B) {
	files := manyFolders(2*countedFolders, 4)
	s := NewSampler(InferenceSampleK)
	for _, f := range files {
		if err := s.Add(f.key, f.size); err != nil {
			b.Fatal(err)
		}
	}
	rules, err := Learn(context.Background(), s, "")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		lane := rules.Count(int64(len(files))).Lane()
		for _, f := range files {
			if err := lane.Add(f.key, f.size); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// UnknownCount (-1) lets a streaming caller recount or count across lanes
// without knowing the total file count upfront while keeping numeric range
// evidence bounded by rangeChunks.
func TestCountAndRecountUnbounded(t *testing.T) {
	ctx := context.Background()

	// Complete range of 5,000 sequential files: exceeds rangeChunkSize (4096),
	// so clamping scopeNames to 0 would falsely drop continuity, whereas
	// UnknownCount must match Compute and bounded Count(N).
	var seq []file
	for i := range 5000 {
		seq = append(seq, file{fmt.Sprintf("runs/part-%06d.csv", i), 100})
	}
	s := NewSampler(InferenceSampleK)
	feed(t, s, seq)
	rules, err := Learn(ctx, s, "runs/")
	if err != nil {
		t.Fatal(err)
	}
	wantSum, err := Compute(ctx, scopeScan(seq, "runs/"))
	if err != nil {
		t.Fatal(err)
	}
	if wantSum.Top[0].Fields[0].Statistics.Range != "complete" {
		t.Fatalf("precondition failed: want complete range, got %s", wantSum.Top[0].Fields[0].Statistics.Range)
	}

	recSum, err := rules.Recount(ctx, func(add func(string, int64) error) error {
		for _, f := range seq {
			if err := add(f.key, f.size); err != nil {
				return err
			}
		}
		return nil
	}, UnknownCount)
	if err != nil {
		t.Fatalf("Recount(UnknownCount): %v", err)
	}
	if got, want := everything(t, recSum), everything(t, wantSum); got != want {
		t.Fatalf("Recount(UnknownCount) != Compute:\n got %s\nwant %s", got, want)
	}

	// Parallel 4-lane Count(UnknownCount) matches Compute.
	c := rules.Count(UnknownCount)
	var wg sync.WaitGroup
	for laneIdx := range 4 {
		wg.Go(func() {
			lane := c.Lane()
			for i := laneIdx; i < len(seq); i += 4 {
				if err := lane.Add(seq[i].key, seq[i].size); err != nil {
					t.Error(err)
					return
				}
			}
			if err := c.Fold(lane); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	parSum, err := c.Summary(ctx, scopeOf(t, seq, "runs/"))
	if err != nil {
		t.Fatalf("Count(UnknownCount).Summary: %v", err)
	}
	if got, want := everything(t, parSum), everything(t, wantSum); got != want {
		t.Fatalf("Count(UnknownCount) != Compute:\n got %s\nwant %s", got, want)
	}

	// Sparse numbers fitting within rangeChunks (<= 1,024 distinct chunks) but
	// exceeding bounded scopeNames+rangeChunkSize keep chunk evidence under
	// UnknownCount (giving an exact Missing count), whereas bounded Compute
	// drops chunks and leaves Missing nil.
	var twoChunk []file
	for i := range 299 {
		twoChunk = append(twoChunk, file{fmt.Sprintf("runs/part-%07d.csv", i), 100})
	}
	twoChunk = append(twoChunk, file{"runs/part-1000000.csv", 100})
	twoChunkRec, err := rules.Recount(ctx, func(add func(string, int64) error) error {
		for _, f := range twoChunk {
			if err := add(f.key, f.size); err != nil {
				return err
			}
		}
		return nil
	}, UnknownCount)
	if err != nil {
		t.Fatalf("twoChunk Recount(UnknownCount): %v", err)
	}
	if st := twoChunkRec.Top[0].Fields[0].Statistics; st.Range != "incomplete" || st.Missing == nil || *st.Missing != 999701 {
		t.Fatalf("twoChunk Recount(UnknownCount): range=%q missing=%v, want incomplete/999701", st.Range, st.Missing)
	}

	// Sparse numbers exceeding rangeChunks (1,024 distinct chunks) still cap
	// memory cleanly; pigeonhole proves the range is incomplete while leaving
	// Missing nil because chunk tracking was dropped.
	var sparse []file
	for i := range rangeChunks + 50 {
		sparse = append(sparse, file{fmt.Sprintf("runs/part-%09d.csv", i*rangeChunkSize), 100})
	}
	sparseSum, err := rules.Recount(ctx, func(add func(string, int64) error) error {
		for _, f := range sparse {
			if err := add(f.key, f.size); err != nil {
				return err
			}
		}
		return nil
	}, UnknownCount)
	if err != nil {
		t.Fatalf("sparse Recount(UnknownCount): %v", err)
	}
	if st := sparseSum.Top[0].Fields[0].Statistics; st.Missing != nil || st.Range != "incomplete" {
		t.Fatalf("expected incomplete range with nil Missing past rangeChunks, got range=%q missing=%v", st.Range, st.Missing)
	}

	// MaxInt64 bound works cleanly without overflowing uint64 addition.
	maxC := rules.Count(math.MaxInt64)
	ml := maxC.Lane()
	for _, f := range seq {
		if err := ml.Add(f.key, f.size); err != nil {
			t.Fatal(err)
		}
	}
	if err := maxC.Fold(ml); err != nil {
		t.Fatal(err)
	}
	maxSum, err := maxC.Summary(ctx, scopeOf(t, seq, "runs/"))
	if err != nil {
		t.Fatalf("Count(MaxInt64): %v", err)
	}
	if got, want := everything(t, maxSum), everything(t, wantSum); got != want {
		t.Fatalf("Count(MaxInt64) != Compute")
	}

	// Non-negative bound 0 rejects any recorded file in both Count and Recount.
	zero := rules.Count(0)
	zl := zero.Lane()
	if err := zl.Add(seq[0].key, seq[0].size); err != nil {
		t.Fatal(err)
	}
	if _, err := zero.Summary(ctx, scopeOf(t, seq[:1], "runs/")); err == nil {
		t.Fatal("expected Count(0) to reject 1 recorded file")
	}
	if _, err := rules.Recount(ctx, func(add func(string, int64) error) error {
		return add(seq[0].key, seq[0].size)
	}, 0); err == nil {
		t.Fatal("expected Recount(0) to reject 1 recorded file")
	}

	// Negative bounds below UnknownCount fail in both Count and Recount.
	if _, err := rules.Recount(ctx, func(add func(string, int64) error) error { return nil }, -2); err == nil {
		t.Fatal("expected Recount(-2) to fail")
	}
	neg := rules.Count(-2)
	if _, err := neg.Summary(ctx, ScopeFigures{}); err == nil {
		t.Fatal("expected Count(-2).Summary to fail")
	}
}
