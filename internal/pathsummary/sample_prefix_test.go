// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
			fresh, err := Learn(t.Context(), s, prefix)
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
	fresh, err := Learn(t.Context(), s, prefix)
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
		fresh, err := Learn(t.Context(), s, prefix)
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
	if n := cap(s.uniform) + cap(s.prefixed.uniform); n > s.Limit() {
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

// testdata/sampler/main.json is goldenOf as the previous release computes
// it: this file's goldenListing, goldenRecord and goldenOf, run against
// that release's package with the record written out as indented JSON.
// A listing with no key that a prefix would make eligible gives the same
// sample, rules, estimate and on-demand summary, but for the algorithm
// versions they name. Two differences the record cannot show: the heavy
// files of one size are ordered by another half of the hash, and the
// uniform sample no longer keeps room for one name past its limit.
func TestSamplerMatchesThePreviousRelease(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "sampler", "main.json"))
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.ReplaceAll(data, []byte("sample-frozen-8"), []byte(countVersion))
	data = bytes.ReplaceAll(data, []byte("sample-estimate-1"), []byte(estimateVersion))
	var want goldenRecord
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	// Compare the encodings: an Example keeps a digest that JSON leaves out.
	wantJSON, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	gotJSON, err := json.MarshalIndent(goldenOf(t), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("differs from the previous release:\n%s", gotJSON)
	}
}

// goldenListing is a listing with no key that a folder prefix would make
// eligible: names in folders, file names with a brace, file names too long
// to take part, folder markers and files of unknown size. No two sizes
// are equal, so which files are the largest does not depend on the order
// that breaks a tie.
func goldenListing() []Example {
	var rows []Example
	for i := range 600 {
		key, size := fmt.Sprintf("set-%d/part-%05d.csv", i%7, i), int64(i*7919%6007+1)
		switch i % 9 {
		case 1:
			key = fmt.Sprintf("set-%d/{part}-%d.csv", i%7, i)
		case 2:
			key = fmt.Sprintf("set-%d/%s-%d.bin", i%7, strings.Repeat("x", TemplateKeyBytes), i)
		case 3:
			key, size = fmt.Sprintf("set-%d/folder-%d/", i%7, i), 0
		case 4:
			size = UnknownLength
		}
		rows = append(rows, Example{Key: key, Size: size})
	}
	return rows
}

// goldenRecord is what a Sampler of 40 names fed goldenListing holds, the
// rules learned from it for the root, their estimate, and what Compute
// answers of the same listing.
type goldenRecord struct {
	Uniform, Heavy, Rest []string
	Rejected             string
	Partial              bool
	Files, Eligible      Measure
	Unnamed              int64
	Reasons              map[string]bool
	Largest              []Example
	Rules, Estimate      json.RawMessage
	Compute              json.RawMessage
}

func goldenOf(t *testing.T) goldenRecord {
	t.Helper()
	listing := goldenListing()
	s := NewSampler(40)
	for _, x := range listing {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	state := stateOf(s)
	rules, err := Learn(t.Context(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	estimate, err := rules.Summarize(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	computed, err := Compute(t.Context(), fromRows(listing))
	if err != nil {
		t.Fatal(err)
	}
	r := goldenRecord{Uniform: state.Uniform, Heavy: state.Heavy, Rest: state.Rest, Rejected: state.Rejected, Partial: state.Partial,
		Files: state.Files, Eligible: state.Eligible, Unnamed: state.Unnamed, Reasons: state.Reasons, Largest: state.Largest}
	if r.Rules, err = json.Marshal(rules); err != nil {
		t.Fatal(err)
	}
	r.Estimate, r.Compute = json.RawMessage(encode(t, estimate)), json.RawMessage(encode(t, computed))
	return r
}

// Whole keys and names that a prefix makes eligible split the slots evenly
// when both are many, and either lends the other the slots it leaves
// unused, whichever arrives first and however the files are merged.
func TestSamplerLendsSlots(t *testing.T) {
	const limit = 32
	deep := strings.Repeat("d/", TemplateDepthLimit)
	for _, tc := range []struct{ whole, relative, wantWhole, wantRelative, heavyWhole, heavyRelative int }{
		{100, 3, limit - 3, 3, limit/2 - 3, 3},
		{3, 100, 3, limit - 3, 3, limit/2 - 3},
		{100, 100, limit / 2, limit / 2, limit / 4, limit / 4},
	} {
		var wholeFiles, relativeFiles []file
		for i := range tc.whole {
			wholeFiles = append(wholeFiles, file{fmt.Sprintf("%spart-%03d.bin", deep[:2*(TemplateDepthLimit-2)], i), int64(i)})
		}
		for i := range tc.relative {
			relativeFiles = append(relativeFiles, file{fmt.Sprintf("%spart-%03d.bin", deep, i), int64(i)})
		}
		first, second := NewSampler(limit), NewSampler(limit)
		feed(t, first, wholeFiles)
		feed(t, first, relativeFiles)
		feed(t, second, relativeFiles)
		feed(t, second, wholeFiles)
		merged, other := NewSampler(limit), NewSampler(limit)
		feed(t, merged, relativeFiles)
		feed(t, other, wholeFiles)
		if err := merged.Merge(other); err != nil {
			t.Fatal(err)
		}
		for _, s := range []*Sampler{first, second, merged} {
			r := s.prefixed
			if len(s.uniform) != tc.wantWhole || len(r.uniform) != tc.wantRelative ||
				len(s.heavy) != tc.heavyWhole || len(r.heavy) != tc.heavyRelative {
				t.Errorf("%d whole and %d relative names: kept %d and %d, heavy %d and %d",
					tc.whole, tc.relative, len(s.uniform), len(r.uniform), len(s.heavy), len(r.heavy))
			}
		}
	}
}

// Below a deep prefix every name takes part, and a folder marker there
// takes no part for its own reason. The estimate must not report the
// depth of the whole keys, which the prefix removes.
func TestSamplerRelativeReasons(t *testing.T) {
	prefix := strings.Repeat("d/", TemplateDepthLimit)
	files := []file{{prefix + "empty/", 0}}
	for i := range 100 {
		files = append(files, file{fmt.Sprintf("%spart-%03d.bin", prefix, i), 1})
	}
	s := NewSampler(32)
	feed(t, s, files)
	rules, err := Learn(t.Context(), s, prefix)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := rules.Summarize(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(summary.Inference.Reasons, "depth_limit") || !slices.Contains(summary.Inference.Reasons, "sample_limit") {
		t.Fatalf("reasons %v", summary.Inference.Reasons)
	}
	root, err := Learn(t.Context(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	if summary, err = root.Summarize(t.Context(), s); err != nil || !slices.Contains(summary.Inference.Reasons, "depth_limit") {
		t.Fatalf("root reasons %v, %v", summary.Inference.Reasons, err)
	}
}

// A key longer than a sample keeps can still be eligible below a long
// prefix. Its prefix's eligible files are then not all counted, and no
// estimate rests on them.
func TestSamplerUnkeptRelativeName(t *testing.T) {
	prefix := strings.Repeat("x", 3*TemplateKeyBytes) + "/"
	files := []file{{prefix + strings.Repeat("y", TemplateKeyBytes-4) + ".bin", 1}}
	for i := range 100 {
		files = append(files, file{fmt.Sprintf("%spart-%03d.bin", prefix, i), 1})
	}
	s := NewSampler(32)
	feed(t, s, files)
	if s.CanEstimate(prefix) || !s.CanEstimate("") {
		t.Fatal("estimates a population it did not count")
	}
}

// A file name of exactly the eligible length takes part once its folder,
// however long, is removed.
func TestSamplerLongestRelativeName(t *testing.T) {
	prefix := strings.Repeat("x", 2*TemplateKeyBytes) + "/"
	s := NewSampler(4)
	for i := range 10 {
		if err := s.Add(fmt.Sprintf("%s%0*d", prefix, TemplateKeyBytes, i), 1); err != nil {
			t.Fatal(err)
		}
	}
	if s.prefixed == nil || s.prefixed.eligible.Count != 10 || s.minPrefix != len(prefix) {
		t.Fatal("the names are not sampled relative to their folder")
	}
}

// Under runs/ the deep names take part and the names below a folder with
// a brace do not. The estimate covers the names that take part whole,
// counts them alone as eligible, and says that the sample was limited.
func TestSamplerSomeRelativeNames(t *testing.T) {
	const prefix = "runs/"
	deep := prefix + strings.Repeat("d/", TemplateDepthLimit-1)
	var files []file
	for i := range 200 {
		files = append(files, file{fmt.Sprintf("%sa-%03d.bin", prefix, i), 1},
			file{fmt.Sprintf("%sb-%03d.bin", deep, i), 1},
			file{fmt.Sprintf("%s{x}/c-%03d.bin", prefix, i), 1})
	}
	s := NewSampler(64)
	feed(t, s, files)
	if s.CanEstimate(prefix) {
		t.Fatal("some of the names need more than the prefix removed")
	}
	rules, err := Learn(t.Context(), s, prefix)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := rules.Summarize(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	e := summary.Inference.Estimate
	if e == nil || e.Eligible != 200 || !slices.Contains(summary.Inference.Reasons, "sample_limit") {
		t.Fatalf("estimate %+v, reasons %v", e, summary.Inference.Reasons)
	}
	for _, row := range summary.Top {
		if !strings.HasPrefix(row.Template, "a-") {
			t.Errorf("row %s is not of the names that take part whole", row.Template)
		}
	}
}

// No registered path has a NUL in its name, so removing a prefix never
// makes eligible a key with one in a folder's name. Such a key takes no
// slot.
func TestSamplerNULInFolderName(t *testing.T) {
	s := NewSampler(4)
	for i := range 10 {
		if err := s.Add(fmt.Sprintf("a\x00/part-%03d.bin", i), 1); err != nil {
			t.Fatal(err)
		}
	}
	if s.prefixed != nil {
		t.Fatal("sampled keys that no prefix makes eligible")
	}
}
