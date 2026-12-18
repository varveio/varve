// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// A prefix can keep every whole key out of discovery even though the
// relative names form a single pattern. Crossing the sample limit must
// not lose that pattern, or admit it at the root.
func TestSamplerRelativeNames(t *testing.T) {
	const limit = 32
	for _, prefix := range []string{"runs/{v1}/", strings.Repeat("d/", TemplateDepthLimit), strings.Repeat("x", TemplateKeyBytes) + "/"} {
		var files []file
		for i := range 3*limit + 1 {
			files = append(files, file{fmt.Sprintf("%spart-%03d.bin", prefix, i), int64(i)})
		}
		whole := NewSampler(limit)
		feed(t, whole, files)

		// A complete part, a reduced one and an already sampled one.
		merged := NewSampler(limit + 10)
		feed(t, merged, files[:limit+5])
		merged.Reduce(limit)
		for _, part := range [][]file{files[limit+5 : limit+9], files[limit+9:]} {
			s := NewSampler(limit)
			feed(t, s, part)
			if err := merged.Merge(s); err != nil {
				t.Fatal(err)
			}
		}
		var first string
		for _, s := range []*Sampler{whole, merged} {
			if s.Retained() > limit+heavySlots {
				t.Fatalf("retained %d names", s.Retained())
			}
			fresh, err := LearnForCount(t.Context(), s, prefix)
			if err != nil {
				t.Fatal(err)
			}
			count := countOnLanes(t, fresh, files, 2, 1)
			if count.Matched.Count != int64(len(files)) || *count.Inference.SampleSize != limit {
				t.Fatalf("prefix %.20q: learned from %d, matched %d of %d", prefix, *count.Inference.SampleSize, count.Matched.Count, len(files))
			}
			rules, err := Learn(t.Context(), s, prefix)
			if err != nil {
				t.Fatal(err)
			}
			summary, err := rules.Summarize(t.Context(), s)
			if err != nil {
				t.Fatal(err)
			}
			if e := summary.Inference.Estimate; e == nil || e.Eligible != int64(len(files)) || e.Covered != 1 {
				t.Fatalf("estimate %+v", e)
			}
			if got := encode(t, summary); first == "" {
				first = got
			} else if first != got {
				t.Fatal("estimate depends on partition")
			}
			root, err := Learn(t.Context(), s, "")
			if err != nil || root.sampled != 0 {
				t.Fatalf("unexpected root sample: %+v, %v", root, err)
			}
		}
	}
}

// A second brace inside the scope leaves some names ineligible. A fresh
// count can still discover the other files, but a sample cannot establish
// how many of the unsampled keys qualified.
func TestSamplerMixedRelativeNames(t *testing.T) {
	const prefix = "{v1}/"
	var files []file
	for i := range 128 {
		files = append(files, file{fmt.Sprintf("%spart-%03d.bin", prefix, i), 1})
	}
	files = append(files, file{prefix + "{nested}/other.bin", 1234})
	s := NewSampler(32)
	feed(t, s, files)
	fresh, err := LearnForCount(t.Context(), s, prefix)
	if err != nil {
		t.Fatal(err)
	}
	if n := countOnLanes(t, fresh, files, 1, 1).Matched.Count; n != 128 {
		t.Fatalf("matched %d, want 128", n)
	}
	rules, err := Learn(t.Context(), s, prefix)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := rules.Summarize(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	if s.CanEstimate(prefix) || !s.CanEstimate("") || !summary.Inference.Capped || len(summary.Top) != 0 {
		t.Fatalf("unsupported estimate %+v", summary.Inference)
	}
}

// One eligible whole key must not evict a folder's relative names. A
// second read can then count the same files as a read of that folder.
func TestSamplerMixedWholeKeys(t *testing.T) {
	const limit = 32
	prefix := strings.Repeat("d/", TemplateDepthLimit-1)
	var files []file
	for i := range 4 * limit {
		files = append(files, file{fmt.Sprintf("%sshard/part-%03d.bin", prefix, i), 1})
	}
	direct := file{prefix + "README", 1000}
	files = append(files, direct)
	whole := NewSampler(limit)
	feed(t, whole, files)

	first := NewSampler(limit)
	feed(t, first, []file{direct})
	feed(t, first, files[:len(files)-1])

	merged := NewSampler(2 * limit)
	feed(t, merged, files[:len(files)-1])
	other := NewSampler(limit)
	feed(t, other, []file{direct})
	if err := merged.Merge(other); err != nil {
		t.Fatal(err)
	}

	var want string
	for _, s := range []*Sampler{whole, first, merged} {
		if s.Retained() > limit+limit/2 {
			t.Fatalf("retained %d names", s.Retained())
		}
		fresh, err := LearnForCount(t.Context(), s, prefix)
		if err != nil {
			t.Fatal(err)
		}
		count := countOnLanes(t, fresh, files, 2, 1)
		if count.Matched.Count != int64(len(files)-1) || *count.Inference.SampleSize != limit {
			t.Fatalf("learned from %d, matched %d of %d", *count.Inference.SampleSize, count.Matched.Count, len(files))
		}
		rules, err := Learn(t.Context(), s, prefix)
		if err != nil {
			t.Fatal(err)
		}
		summary, err := rules.Summarize(t.Context(), s)
		if err != nil {
			t.Fatal(err)
		}
		if e := summary.Inference.Estimate; e == nil || e.Eligible != int64(len(files)) || e.Covered != float64(len(files)-1)/float64(len(files)) {
			t.Fatalf("estimate %+v", e)
		}
		if got := encode(t, summary); want == "" {
			want = got
		} else if got != want {
			t.Fatal("estimate depends on a merge or the order of the keys")
		}
		root, err := Learn(t.Context(), s, "")
		if err != nil || root.sampled != 1 {
			t.Fatalf("unexpected root sample: %+v, %v", root, err)
		}
	}
}

// Mixing a rare layout with a dominant one must not give the rare
// layout half the estimate. Compare both selections with a single
// priority order over the entire eligible population.
func TestSamplerMixedPriorities(t *testing.T) {
	const limit = 33
	prefix := strings.Repeat("d/", TemplateDepthLimit-1)
	for _, direct := range []int{1, 7, 17, 32, 200, 398} {
		s := NewSampler(limit)
		var all []sampleItem
		for i := range 400 {
			key := prefix
			if i >= direct {
				key += "shard/"
			}
			key += fmt.Sprintf("part-%03d.bin", i)
			size := int64(i % 5)
			if err := s.Add(key, size); err != nil {
				t.Fatal(err)
			}
			d := digest(key)
			all = append(all, sampleItem{x: Example{Key: key, Size: size}, hash: [16]byte(d[:16])})
		}
		view := s.forPrefix(prefix)
		check := func(got []sampleItem, less func(sampleItem, sampleItem) bool, minimum int) {
			t.Helper()
			slices.SortFunc(all, func(a, b sampleItem) int { return cmpBy(less, a, b) })
			if len(got) < minimum || !slices.Equal(got, all[:len(got)]) {
				t.Fatalf("%d direct files: %d selected names differ from global priorities", direct, len(got))
			}
		}
		check(view.uniform, sampleLess, limit/2)
		check(view.heavy, heavyLess, limit/4)
	}
}

// A folder above the first qualifying prefix has the same eligible
// population as the root. It must not train on the deeper names.
func TestSamplerAboveRelativeNames(t *testing.T) {
	const folder = "runs/"
	s := NewSampler(512)
	for i := range 300 {
		for _, path := range []string{folder, folder + "{v1}/"} {
			if err := s.Add(fmt.Sprintf("%spart-%03d.bin", path, i), 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.Reduce(32)
	if n := cap(s.uniform) + cap(s.relative.uniform); n > s.Limit() {
		t.Fatalf("kept room for %d names at limit %d", n, s.Limit())
	}
	root, err := Learn(t.Context(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := Learn(t.Context(), s, folder)
	if err != nil {
		t.Fatal(err)
	}
	if !s.CanEstimate(folder) || rules.eligible != 300 || rules.sampled != root.sampled {
		t.Fatalf("learned from %d of %d, root learned from %d of %d", rules.sampled, rules.eligible, root.sampled, root.eligible)
	}
}
