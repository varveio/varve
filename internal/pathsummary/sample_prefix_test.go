// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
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
	if !summary.Inference.Capped || len(summary.Top) != 0 {
		t.Fatalf("unsupported estimate %+v", summary.Inference)
	}
}
