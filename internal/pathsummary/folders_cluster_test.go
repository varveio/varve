// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// naiveClustersBudgeted is the ungrouped reference clustering algorithm with
// the original seed and extend budget charges, used to verify that signature
// grouping never gets less far than the ungrouped code under any finite budget.
func naiveClustersBudgeted(candidates []*sibling, limit int) [][]*sibling {
	work := &folderWork{ctx: context.Background(), limit: limit}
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
		if !work.affordAt(workStageSeed, cost) {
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
			if !work.affordAt(workStageExtend, len(c.tails)*(len(members)+1)) {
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

func naiveClusters(candidates []*sibling) [][]*sibling {
	return naiveClustersBudgeted(candidates, -1)
}

func clusterNames(cs [][]*sibling) [][]string {
	out := make([][]string, len(cs))
	for i, c := range cs {
		names := make([]string, len(c))
		for j, s := range c {
			names[j] = s.name
		}
		out[i] = names
	}
	return out
}

func assertClustersEqual(t *testing.T, got, want [][]*sibling) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("clusters differ:\n got %v\nwant %v", clusterNames(got), clusterNames(want))
	}
	for i := range want {
		if !slices.Equal(got[i], want[i]) {
			t.Fatalf("cluster %d differs:\n got %v\nwant %v", i, clusterNames(got), clusterNames(want))
		}
	}
}

func runClustersUnbounded(candidates []*sibling) [][]*sibling {
	fs := &folderSearch{folderWork: &folderWork{ctx: context.Background(), limit: -1}}
	return fs.clusters(candidates)
}

func TestClustersMatchesNaiveDeterministic(t *testing.T) {
	cases := []struct {
		name       string
		candidates []*sibling
		wantNames  [][]string // optional explicit expectation in addition to naiveClusters
	}{
		{
			// Counterexample where seeding a group only once loses [c a]:
			// a fails because d shrinks core to {A}; b then claims d; c retries and pairs with a.
			name: "failed_seed_group_retries_after_assignment",
			candidates: []*sibling{
				{name: "a", lo: 10, hi: 14, tails: map[string]int{"A": 2, "B": 2}},
				{name: "b", lo: 20, hi: 24, tails: map[string]int{"X": 2, "Y": 2}},
				{name: "c", lo: 30, hi: 34, tails: map[string]int{"A": 2, "B": 2}},
				{name: "d", lo: 40, hi: 44, tails: map[string]int{"A": 2, "X": 1, "Y": 1}},
			},
			wantNames: [][]string{{"b", "d"}, {"c", "a"}},
		},
		{
			// A sibling with one distinct tail (len(tails) == 1) that still satisfies
			// 2*sumTails >= files && sumTails >= 2 must remain in byTail because it
			// joins and shrinks an earlier seed's core to size 1.
			name: "single_tail_sibling_shrinks_core_to_one",
			candidates: []*sibling{
				{name: "a", lo: 0, hi: 4, tails: map[string]int{"A": 2, "B": 2}},
				{name: "b", lo: 4, hi: 8, tails: map[string]int{"A": 4}},
				{name: "c", lo: 8, hi: 12, tails: map[string]int{"A": 2, "B": 2}},
			},
			wantNames: [][]string{},
		},
		{
			name: "empty_tails_and_precheck_failed_in_byTail",
			candidates: []*sibling{
				{name: "empty1", lo: 100, hi: 105, tails: map[string]int{}},
				{name: "empty2", lo: 105, hi: 110, tails: map[string]int{}},
				// Fails 2*sumTails >= files (2*2 < 6) while sharing tails with valid siblings.
				{name: "low_cov", lo: 110, hi: 116, tails: map[string]int{"A": 1, "B": 1}},
				// Fails sumTails >= 2 while sharing a tail.
				{name: "one_tail", lo: 116, hi: 117, tails: map[string]int{"A": 1}},
				{name: "ok1", lo: 200, hi: 204, tails: map[string]int{"A": 2, "B": 2}},
				{name: "ok2", lo: 300, hi: 304, tails: map[string]int{"A": 2, "B": 2}},
			},
			wantNames: [][]string{{"ok1", "ok2"}},
		},
		{
			// Multiple interleaved copies across groups with varying lo offsets.
			name: "interleaved_identical_groups_varying_lo",
			candidates: []*sibling{
				{name: "s0", lo: 5, hi: 10, tails: map[string]int{"A": 2, "B": 2, "C": 1}},
				{name: "s1", lo: 100, hi: 104, tails: map[string]int{"A": 2, "B": 2}},
				{name: "s2", lo: 200, hi: 205, tails: map[string]int{"A": 2, "B": 2, "C": 1}},
				{name: "s3", lo: 300, hi: 304, tails: map[string]int{"X": 2, "Y": 2}},
				{name: "s4", lo: 400, hi: 404, tails: map[string]int{"A": 2, "B": 2}},
				{name: "s5", lo: 500, hi: 504, tails: map[string]int{"X": 2, "Y": 2}},
			},
			wantNames: [][]string{{"s0", "s1", "s2", "s4"}, {"s3", "s5"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := naiveClusters(tc.candidates)
			got := runClustersUnbounded(tc.candidates)
			assertClustersEqual(t, got, want)
			if tc.wantNames != nil {
				gotNames := clusterNames(got)
				if len(gotNames) != len(tc.wantNames) {
					t.Fatalf("got %v, want explicit %v", gotNames, tc.wantNames)
				}
				for i := range tc.wantNames {
					if !slices.Equal(gotNames[i], tc.wantNames[i]) {
						t.Fatalf("cluster %d: got %v, want explicit %v", i, gotNames, tc.wantNames)
					}
				}
			}
		})
	}
}

func TestClustersMatchesNaiveRandom(t *testing.T) {
	shapes := []string{"A", "B", "C", "D"}
	rng := rand.New(rand.NewPCG(20261219, 42))

	for trial := range 300 {
		// Build 3-6 base templates, deriving some as subsets/supersets so
		// core shrinking and multi-seed interference occur frequently.
		numTemplates := 3 + rng.IntN(4)
		templates := make([]map[string]int, numTemplates)
		for ti := range numTemplates {
			m := map[string]int{}
			if ti > 0 && rng.IntN(2) == 0 {
				// Copy an earlier template and mutate one shape.
				for k, v := range templates[rng.IntN(ti)] {
					m[k] = v
				}
				sh := shapes[rng.IntN(len(shapes))]
				if _, ok := m[sh]; ok && rng.IntN(2) == 0 {
					delete(m, sh)
				} else {
					m[sh] = 1 + rng.IntN(3)
				}
			} else {
				for _, sh := range shapes {
					if rng.IntN(2) == 0 {
						m[sh] = 1 + rng.IntN(3)
					}
				}
			}
			templates[ti] = m
		}

		n := 2 + rng.IntN(16)
		candidates := make([]*sibling, n)
		offset := rng.IntN(50)
		for i := range n {
			base := templates[rng.IntN(numTemplates)]
			tails := make(map[string]int, len(base))
			sum := 0
			for k, v := range base {
				tails[k] = v
				sum += v
			}
			invalid := rng.IntN(4)
			lo := offset
			hi := lo + sum + invalid
			offset = hi + rng.IntN(7)
			candidates[i] = &sibling{
				name:  fmt.Sprintf("s%02d", i),
				lo:    lo,
				hi:    hi,
				tails: tails,
			}
		}

		t.Run(fmt.Sprint(trial), func(t *testing.T) {
			want := naiveClusters(candidates)
			got := runClustersUnbounded(candidates)
			assertClustersEqual(t, got, want)

			// Finite budget trial: grouped clusters must always return a prefix of
			// the unbounded result and get at least as far as the ungrouped code on
			// the exact same budget.
			budget := 1 + rng.IntN(64)
			limited := &folderSearch{folderWork: &folderWork{ctx: context.Background(), limit: budget}}
			gotLimited := limited.clusters(candidates)
			naiveLimited := naiveClustersBudgeted(candidates, budget)
			if len(gotLimited) > len(want) {
				t.Fatalf("budget %d: limited returned %d clusters > unbounded %d", budget, len(gotLimited), len(want))
			}
			assertClustersEqual(t, gotLimited, want[:len(gotLimited)])
			if len(gotLimited) < len(naiveLimited) {
				t.Fatalf("budget %d: grouped got %d clusters < ungrouped %d (grouped=%v ungrouped=%v)",
					budget, len(gotLimited), len(naiveLimited), clusterNames(gotLimited), clusterNames(naiveLimited))
			}
		})
	}
}

func FuzzClustersMatchesNaive(f *testing.F) {
	// Seed with a failed seed group retried after another cluster assigns, a
	// single-tail core shrink, and precheck-failed / empty-tail siblings.
	// Format: 5 bytes per sibling = [countA, countB, countX, countY, invalid] (each mod 4).
	f.Add([]byte{
		2, 2, 0, 0, 0,
		0, 0, 2, 2, 0,
		2, 2, 0, 0, 0,
		2, 0, 1, 1, 0,
	})
	f.Add([]byte{
		2, 2, 0, 0, 0,
		4, 0, 0, 0, 0,
		2, 2, 0, 0, 0,
	})
	f.Add([]byte{
		0, 0, 0, 0, 3,
		1, 1, 0, 0, 4,
		2, 2, 0, 0, 0,
		2, 2, 0, 0, 0,
	})

	shapes := []string{"A", "B", "X", "Y"}
	f.Fuzz(func(t *testing.T, data []byte) {
		n := min(len(data)/5, 16)
		if n < 2 {
			return
		}
		candidates := make([]*sibling, n)
		offset := 0
		for i := range n {
			b := data[i*5 : i*5+5]
			tails := map[string]int{}
			sum := 0
			for j, sh := range shapes {
				if c := int(b[j] % 4); c > 0 {
					tails[sh] = c
					sum += c
				}
			}
			invalid := int(b[4] % 4)
			candidates[i] = &sibling{
				name:  fmt.Sprintf("f%02d", i),
				lo:    offset,
				hi:    offset + sum + invalid,
				tails: tails,
			}
			offset += sum + invalid + 1
		}
		want := naiveClusters(candidates)
		got := runClustersUnbounded(candidates)
		assertClustersEqual(t, got, want)
	})
}

// TestIdenticalSiblingsClusterWithinTheBudget verifies that large sets of
// identical repeated folders stay well within folderWorkLimit and scale
// linearly with sampled files rather than quadratically in siblings.
func TestIdenticalSiblingsClusterWithinTheBudget(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		siblings int
		shapes   int
	}{
		{512, 32},
		{450, 40},
		{316, 80},
	}

	for _, tc := range cases {
		t.Run(fmt.Sprintf("%dx%d", tc.siblings, tc.shapes), func(t *testing.T) {
			files := tc.siblings * tc.shapes
			keys := make([]Example, 0, files)
			for s := range tc.siblings {
				for f := range tc.shapes {
					keys = append(keys, Example{
						Key:  fmt.Sprintf("runs/sample_%s/report_%s.txt", word(s), word(f)),
						Size: int64(100 + f),
					})
				}
			}
			slices.SortFunc(keys, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })

			s := NewSampler(InferenceSampleK)
			for _, x := range keys {
				if err := s.Add(x.Key, x.Size); err != nil {
					t.Fatal(err)
				}
			}
			rules, stats, err := learnWithWork(ctx, s, "", 0, false)
			if err != nil {
				t.Fatalf("learnWithWork: %v", err)
			}
			sum, err := rules.Recount(ctx, fromRows(keys), int64(len(keys)))
			if err != nil {
				t.Fatalf("Recount: %v", err)
			}
			if len(folderRows(sum)) != 1 {
				t.Fatalf("expected 1 repeated-folder row, got %d (%v); work=%+v", len(folderRows(sum)), templates(sum.Top), stats)
			}
			if stats.Exhausted {
				t.Fatalf("identical %dx%d exhausted folderWorkLimit: %+v", tc.siblings, tc.shapes, stats)
			}
			// Read (1*files) + seed (2*shapes) + weigh (4*files) + fit (<=4*files).
			maxWork := 10*files + 4*tc.shapes
			if stats.Done > maxWork {
				t.Fatalf("work.Done=%d exceeded linear bound %d (files=%d shapes=%d)", stats.Done, maxWork, files, tc.shapes)
			}
		})
	}
}
