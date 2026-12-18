// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/usage"
)

type file struct {
	key  string
	size int64
}

// sampledFiles is a set of keys of every kind a Sampler tells apart:
// eligible names in folders, folder markers, names too long or too deep to
// take part, and files of unknown size.
func sampledFiles(n int, seed uint64) []file {
	random := rand.New(rand.NewPCG(seed, 1))
	var files []file
	for i := range n {
		key := fmt.Sprintf("set-%d/part-%05d.csv", i%7, i)
		size := random.Int64N(1 << 20)
		switch i % 41 {
		case 1:
			key, size = fmt.Sprintf("set-%d/folder-%d/", i%7, i), 0
		case 2:
			key = fmt.Sprintf("set-%d/%s-%d.bin", i%7, strings.Repeat("x", TemplateKeyBytes), i)
		case 3:
			key = fmt.Sprintf("set-%d/%s%d.txt", i%7, strings.Repeat("d/", TemplateDepthLimit), i)
		case 4:
			size = UnknownLength
		}
		files = append(files, file{key, size})
	}
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.key, b.key) })
	return files
}

// feed adds files to s; it may run on a goroutine of its own.
func feed(t *testing.T, s *Sampler, files []file) {
	t.Helper()
	for _, f := range files {
		if err := s.Add(f.key, f.size); err != nil {
			t.Error(err)
			return
		}
	}
}

// samplerState is what a Sampler holds, in an order that does not depend
// on the order it was fed or merged in.
type samplerState struct {
	Uniform, Heavy, Rest []string
	Rejected             string
	Partial              bool
	Files, Eligible      Measure
	Unnamed              int64
	Reasons              map[string]bool
	Largest              []Example
	Prefixed             *samplerState
	MinPrefix, MaxPrefix int
}

func stateOf(s *Sampler) samplerState {
	keys := func(items []sampleItem, sorted bool) []string {
		out := []string{}
		for _, it := range items {
			out = append(out, fmt.Sprintf("%s:%d", it.x.Key, it.x.Size))
		}
		if sorted {
			slices.Sort(out)
		}
		return out
	}
	state := samplerState{
		Uniform: keys(s.uniform, true), Heavy: keys(s.heavy, false), Rest: keys(s.rest, true),
		Files: s.files, Eligible: s.eligible, Unnamed: s.unnamed, Reasons: s.reasons, Largest: s.largest,
	}
	if s.rejected != nil {
		state.Rejected = s.rejected.x.Key
	}
	if s.prefixed != nil {
		prefixed := stateOf(&Sampler{sampleGroup: *s.prefixed})
		state.Prefixed, state.MinPrefix, state.MaxPrefix = &prefixed, s.minPrefix, s.maxPrefix
	}
	state.Partial = s.partial
	return state
}

// Samplers fed the parts of any partition, on lanes of their own and
// merged in any order, hold what one Sampler fed everything holds.
func TestSamplerMergeIsExact(t *testing.T) {
	files := sampledFiles(600, 1)
	for _, limit := range []int{1, 3, 40, 300, 570, 600, 601, 5000} {
		whole := NewSampler(limit)
		feed(t, whole, files)
		want := stateOf(whole)
		if limit >= len(files) && len(want.Rest)+len(want.Uniform) != len(files) {
			t.Fatalf("limit %d: a complete sample holds %d of %d files", limit, len(want.Rest)+len(want.Uniform), len(files))
		}
		if limit == 570 && (whole.eligible.Count > int64(limit) || whole.complete()) {
			t.Fatalf("limit %d: %d eligible files, complete %v", limit, whole.eligible.Count, whole.complete())
		}
		for trial := range 6 {
			random := rand.New(rand.NewPCG(uint64(limit), uint64(trial)))
			owners := make([][]file, 1+random.IntN(9))
			for _, f := range files {
				i := random.IntN(len(owners))
				owners[i] = append(owners[i], f)
			}

			// Each owner's files are read on lanes of their own at once,
			// and each lane's Sampler is merged into the owner's.
			samplers := make([]*Sampler, len(owners))
			var wg sync.WaitGroup
			for i, part := range owners {
				lanes := make([]*Sampler, 1+random.IntN(4))
				split := make([][]file, len(lanes))
				for _, f := range part {
					j := random.IntN(len(lanes))
					split[j] = append(split[j], f)
				}
				for j := range lanes {
					lanes[j] = NewSampler(limit)
					wg.Go(func() { feed(t, lanes[j], split[j]) })
				}
				wg.Wait()
				samplers[i] = lanes[0]
				for _, lane := range lanes[1:] {
					if err := samplers[i].Merge(lane); err != nil {
						t.Fatal(err)
					}
				}
			}

			// Fold the owners in a random order, a merged one again into
			// another as a parent is folded into its own parent.
			random.Shuffle(len(samplers), func(i, j int) { samplers[i], samplers[j] = samplers[j], samplers[i] })
			for len(samplers) > 1 {
				i := random.IntN(len(samplers) - 1)
				before := stateOf(samplers[i+1])
				if err := samplers[i].Merge(samplers[i+1]); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(before, stateOf(samplers[i+1])) {
					t.Fatal("merge changed the sampler merged in")
				}
				samplers = slices.Delete(samplers, i+1, i+2)
			}
			if got := stateOf(samplers[0]); !reflect.DeepEqual(got, want) {
				t.Fatalf("limit %d, trial %d: merged sample differs:\n got %+v\nwant %+v", limit, trial, got, want)
			}
		}
	}
}

// A Sampler cut down to a lower limit (Reduce), or merged with one of a
// lower limit, holds what one of that limit fed the same files holds, in
// room for that limit.
func TestSamplerReduceIsExact(t *testing.T) {
	files := sampledFiles(600, 3)
	for _, large := range []int{40, 300, 600, 5000} {
		for _, limit := range []int{1, 3, 40, 299, 570} {
			if limit > large {
				continue
			}
			whole := NewSampler(limit)
			feed(t, whole, files)
			want := stateOf(whole)

			reduced := NewSampler(large)
			feed(t, reduced, files)
			reduced.Reduce(limit)
			if got := stateOf(reduced); !reflect.DeepEqual(got, want) || reduced.Limit() != limit || cap(reduced.uniform) > limit+1 {
				t.Fatalf("%d cut to %d: limit %d, room %d, sample differs:\n got %+v\nwant %+v", large, limit, reduced.Limit(), cap(reduced.uniform), got, want)
			}

			// Either way round, a merge takes the lower limit.
			for _, lowFirst := range []bool{false, true} {
				low, high := NewSampler(limit), NewSampler(large)
				feed(t, low, files[:250])
				feed(t, high, files[250:])
				into, other := high, low
				if lowFirst {
					into, other = low, high
				}
				if err := into.Merge(other); err != nil {
					t.Fatal(err)
				}
				if got := stateOf(into); !reflect.DeepEqual(got, want) || into.Limit() != limit {
					t.Fatalf("%d merged with %d (low first %t): limit %d, sample differs:\n got %+v\nwant %+v", large, limit, lowFirst, into.Limit(), got, want)
				}
			}
		}
	}
}

// A limit below the heavy slots keeps its heavy files among the largest
// and a training sample within the limit.
func TestSmallLimitKeepsHeavyFiles(t *testing.T) {
	files := sampledFiles(200, 2)
	var sizes []int64
	for _, f := range files {
		if _, ok := eligible(f.key, f.size); ok {
			sizes = append(sizes, f.size)
		}
	}
	slices.Sort(sizes)
	slices.Reverse(sizes)
	for limit := 1; limit <= 2*heavySlots+2; limit++ {
		s := NewSampler(limit)
		feed(t, s, files)
		// These files include recoverable names. Together the two
		// groups must still use exactly the allotted heavy slots.
		h := min(heavySlots, limit/2)
		if len(s.heavy) < (h+1)/2 || len(s.heavy)+len(s.prefixed.heavy) != h {
			t.Fatalf("limit %d: %d whole and %d relative heavy files", limit, len(s.heavy), len(s.prefixed.heavy))
		}
		for i, it := range s.heavy {
			if it.x.Size != sizes[i] {
				t.Fatalf("limit %d: heavy file %d has %d bytes, want %d", limit, i, it.x.Size, sizes[i])
			}
		}
		items, _, _, err := s.training("", map[string]bool{})
		if err != nil || len(items) > limit {
			t.Fatalf("limit %d: %d training names, %v", limit, len(items), err)
		}
	}
}

// Merge refuses no sample, the sample itself and a sum of
// sizes past the largest int64; Add refuses that sum too. Each refusal
// leaves the sample as it was, so that it never claims files it lost.
func TestSamplerRefusals(t *testing.T) {
	s := NewSampler(2)
	if err := s.Add("a/1.bin", math.MaxInt64); err != nil {
		t.Fatal(err)
	}
	before := stateOf(s)
	if err := s.Add("a/2.bin", 1); !errors.Is(err, usage.ErrSizeOverflow) {
		t.Fatalf("a sum of sizes past the largest int64 gave %v", err)
	}
	other := NewSampler(2)
	if err := other.Add("b/1.bin", 1); err != nil {
		t.Fatal(err)
	}
	for _, refused := range []*Sampler{nil, s, other} {
		if err := s.Merge(refused); err == nil {
			t.Fatalf("merge of %v was taken", refused)
		}
	}
	if !reflect.DeepEqual(stateOf(s), before) {
		t.Fatal("a refusal changed the sample")
	}
}

// BenchmarkSamplerAdd feeds 32,768 keys of sizes up to 1 MiB to a Sampler
// of 4,096 names: ordinary keys, and keys too deep to take part unless a
// prefix is removed, mixed in the share each case names.
func BenchmarkSamplerAdd(b *testing.B) {
	deep := strings.Repeat("d/", TemplateDepthLimit)
	for _, tc := range []struct {
		name  string
		every int
	}{{"ordinary", 0}, {"half deep", 2}, {"all deep", 1}} {
		keys := make([]string, 32768)
		sizes := make([]int64, len(keys))
		for i := range keys {
			sizes[i] = int64(i) * 2654435761 % (1 << 20)
			keys[i] = fmt.Sprintf("logs/%02d/%02d/part-%05d.json", i%12, i%28, i)
			if tc.every > 0 && i%tc.every == 0 {
				keys[i] = deep + keys[i]
			}
		}
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				s := NewSampler(4096)
				for i, key := range keys {
					if err := s.Add(key, sizes[i]); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
