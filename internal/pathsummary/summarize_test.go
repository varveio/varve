// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// ownedSummaries summarizes every scope of files as a builder does in one
// read: each file feeds the Sampler of its owner, the deepest of the
// scopes above it, on one of lanes lanes; the lanes are merged, each
// owner's Sampler is folded into the scope above it, and every scope is
// learned and summarized. Scopes are "" and folder prefixes.
func ownedSummaries(t *testing.T, files []file, scopes []string, limit, lanes int, seed uint64) (map[string]Summary, map[string]bool) {
	t.Helper()
	registered := map[string]bool{}
	for _, scope := range scopes {
		registered[scope] = true
	}
	owner := func(key string) string {
		for i := len(key) - 1; i >= 0; i-- {
			if key[i] == '/' && registered[key[:i+1]] {
				return key[:i+1]
			}
		}
		return ""
	}
	parent := func(scope string) string { return owner(strings.TrimSuffix(scope, "/")) }
	random := rand.New(rand.NewPCG(seed, 2))
	samplers := map[string][]*Sampler{}
	for _, scope := range scopes {
		for range lanes {
			samplers[scope] = append(samplers[scope], NewSampler(limit))
		}
	}
	for _, f := range files {
		if err := samplers[owner(f.key)][random.IntN(lanes)].Add(f.key, f.size); err != nil {
			t.Fatal(err)
		}
	}
	merged := map[string]*Sampler{}
	for _, scope := range scopes {
		merged[scope] = samplers[scope][0]
		for _, lane := range samplers[scope][1:] {
			if err := merged[scope].Merge(lane); err != nil {
				t.Fatal(err)
			}
		}
	}

	// The deepest first, so that each scope holds its subtree when it is
	// folded into the one above it.
	byDepth := slices.Clone(scopes)
	slices.SortFunc(byDepth, func(a, b string) int { return strings.Count(b, "/") - strings.Count(a, "/") })
	for _, scope := range byDepth {
		if scope != "" {
			if err := merged[parent(scope)].Merge(merged[scope]); err != nil {
				t.Fatal(err)
			}
		}
	}

	summaries := map[string]Summary{}
	exact := map[string]bool{}
	for _, scope := range scopes {
		rules, err := Learn(context.Background(), merged[scope], scope)
		if err != nil {
			t.Fatal(err)
		}
		if summaries[scope], err = rules.Summarize(context.Background(), merged[scope]); err != nil {
			t.Fatal(err)
		}
		exact[scope] = merged[scope].complete()
	}
	return summaries, exact
}

// pinnedFiles reads a pinned inventory, sorted by key, and the folders
// at its first two levels.
func pinnedFiles(t *testing.T, name string) ([]file, []string) {
	t.Helper()
	var files []file
	folders := map[string]bool{"": true}
	if err := tsvScan(name)(func(key string, size int64) error {
		files = append(files, file{key, size})
		parts := strings.Split(key, "/")
		for depth := 1; depth < len(parts) && depth <= 2; depth++ {
			folders[strings.Join(parts[:depth], "/")+"/"] = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.key, b.key) })
	return files, slices.Sorted(maps.Keys(folders))
}

func scopeScan(files []file, scope string) Scan {
	return func(add func(string, int64) error) error {
		for _, f := range files {
			if key, ok := strings.CutPrefix(f.key, scope); ok {
				if err := add(key, f.size); err != nil {
					return err
				}
			}
		}
		return nil
	}
}

func encode(t *testing.T, s Summary) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A scope whose files all fit in its sample, nested or not, summarizes as
// Compute does; every other is a labeled estimate; and neither depends on
// how its files were split among owners and lanes.
func TestSummarizeFromSample(t *testing.T) {
	for _, name := range []string{"1000G_2504_high_coverage", "data", "release", "bids", "cmip6"} {
		files, scopes := pinnedFiles(t, name)
		computed := map[string]string{}
		for _, limit := range []int{512, 4096, InferenceSampleK} {
			got, exact := ownedSummaries(t, files, scopes, limit, 1, 1)
			again, _ := ownedSummaries(t, files, scopes, limit, 3, 2)
			counts := [2]int{}
			for _, scope := range scopes {
				summary := encode(t, got[scope])
				if again := encode(t, again[scope]); again != summary {
					t.Fatalf("%s:%s at %d: the summary depends on the partition:\n%s\n%s", name, scope, limit, summary, again)
				}
				if !exact[scope] {
					counts[1]++
					checkEstimate(t, got[scope], summary)
					continue
				}
				counts[0]++
				if _, ok := computed[scope]; !ok {
					want, err := Compute(context.Background(), scopeScan(files, scope))
					if err != nil {
						t.Fatal(err)
					}
					computed[scope] = encode(t, want)
				}
				if want := computed[scope]; summary != want {
					t.Fatalf("%s:%s at %d: differs from Compute:\n%s\n%s", name, scope, limit, summary, want)
				}
			}
			if limit == InferenceSampleK && counts[1] > 0 {
				t.Fatalf("%s: %d estimates within the largest sample", name, counts[1])
			}
			t.Logf("%s, limit %d: %d exact, %d estimated", name, limit, counts[0], counts[1])
		}
	}
}

// checkEstimate fails unless s is a labeled estimate of file shares
// alone, at most 1 in all, with rows of file names grouped on what they
// show, and whose JSON, encoded, has only what a sample can prove.
func checkEstimate(t *testing.T, s Summary, encoded string) {
	t.Helper()
	if s.Inference.Method != "sample_estimate" || s.Inference.Estimate == nil || s.Version != "sample-estimate-5" {
		t.Fatalf("unlabeled estimate: %+v", s.Inference)
	}
	var sum float64
	for _, row := range s.Top {
		if row.Share == nil || *row.Share < 0 || *row.Share > 1 || row.Measure != (Measure{}) || row.Rule.Folder != nil {
			t.Fatalf("row %s: share %v, measure %v, folder %v", row.Template, row.Share, row.Measure, row.Rule.Folder)
		}
		sum += *row.Share
	}
	if covered := s.Inference.Estimate.Covered; covered < 0 || covered > 1 || sum > 1+1e-9 || math.Abs(sum-covered) > 1e-9 {
		t.Fatalf("covered %v, rows %v", covered, sum)
	}
	// Grouping reads a row's files and what it shows, and nothing else.
	regrouped := slices.Clone(s.Top)
	for i := range regrouped {
		regrouped[i].Measure.Count = max(1, int64(math.Round(*regrouped[i].Share*float64(s.Total.Count))))
	}
	numberGroups(regrouped)
	for i := range regrouped {
		if regrouped[i].Group != s.Top[i].Group {
			t.Fatalf("row %s is in group %d and shows as one of group %d", s.Top[i].Template, s.Top[i].Group, regrouped[i].Group)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
		t.Fatal(err)
	}
	keys := func(v any) []string { return slices.Sorted(maps.Keys(v.(map[string]any))) }
	if got := keys(decoded); !slices.Equal(got, []string{"algorithm_version", "descriptive_totals", "distinct", "inference", "largest_files", "scope_mode", "top"}) {
		t.Fatalf("estimate gives %v", got)
	}
	for _, row := range decoded["top"].([]any) {
		if got := keys(row); !slices.Equal(got, []string{"estimated_file_share", "examples", "fields", "group", "rule", "template"}) {
			t.Fatalf("estimated row gives %v", got)
		}
		for _, field := range row.(map[string]any)["fields"].([]any) {
			if got := keys(field); !slices.Equal(got, []string{"name", "position", "type"}) {
				t.Fatalf("estimated field gives %v", got)
			}
		}
	}
}

// Summarize leaves its rules as they were: a second summary is the first.
func TestSummarizeTwice(t *testing.T) {
	files, _ := pinnedFiles(t, "1000G_2504_high_coverage")
	for _, limit := range []int{4096, InferenceSampleK} {
		s := NewSampler(limit)
		feed(t, s, files)
		rules, err := Learn(context.Background(), s, "")
		if err != nil {
			t.Fatal(err)
		}
		first, err := rules.Summarize(context.Background(), s)
		if err != nil {
			t.Fatal(err)
		}
		second, err := rules.Summarize(context.Background(), s)
		if err != nil || encode(t, first) != encode(t, second) {
			t.Fatalf("limit %d: second summary differs (%v)", limit, err)
		}
	}
}

// A sample of 4,096 of about 100,000 files estimates the share of files
// of a layout that holds most of them within three standard errors of its
// counted share.
func TestEstimatedShareOfDominantLayout(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 7))
	var files []file
	words := []string{"alpha", "beta", "gamma", "delta", "notes", "draft"}
	for i := range 120000 {
		switch {
		case random.Float64() < 0.7:
			files = append(files, file{fmt.Sprintf("runs/r%03d/part-%06d.parquet", i%500, i), 1<<20 + random.Int64N(1<<20)})
		case random.Float64() < 0.5:
			files = append(files, file{fmt.Sprintf("misc/%s %s %c.txt", words[random.IntN(6)], words[random.IntN(6)], 'a'+random.IntN(26)), random.Int64N(1 << 12)})
		default:
			files = append(files, file{fmt.Sprintf("img/%s/%x.png", words[random.IntN(6)], random.Uint64()), random.Int64N(1 << 16)})
		}
	}
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.key, b.key) })
	files = slices.CompactFunc(files, func(a, b file) bool { return a.key == b.key })

	s := NewSampler(4096)
	feed(t, s, files)
	rules, err := Learn(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	estimate, err := rules.Summarize(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	counted, err := Compute(context.Background(), scopeScan(files, ""))
	if err != nil {
		t.Fatal(err)
	}
	if estimate.Total != counted.Total {
		t.Fatalf("totals %v, counted %v", estimate.Total, counted.Total)
	}
	const template = "runs/r{1}/part-{2}.parquet"
	row := slices.IndexFunc(estimate.Top, func(r Row) bool { return r.Template == template })
	want := slices.IndexFunc(counted.Top, func(r Row) bool { return r.Template == template })
	if row < 0 || want < 0 {
		t.Fatalf("no row %s: %s", template, encode(t, estimate))
	}
	share := *estimate.Top[row].Share
	counted0 := float64(counted.Top[want].Measure.Count) / float64(counted.Total.Count)
	tolerance := 3 * math.Sqrt(counted0*(1-counted0)/4096)
	if math.Abs(share-counted0) > tolerance {
		t.Fatalf("estimated share %.4f of files, counted %.4f, tolerance %.4f", share, counted0, tolerance)
	}
	checkEstimate(t, estimate, encode(t, estimate))
	t.Logf("estimated share %.4f of files, counted %.4f, tolerance %.4f", share, counted0, tolerance)
}
