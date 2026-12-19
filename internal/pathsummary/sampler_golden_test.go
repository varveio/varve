// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// testdata/sampler/main.json is goldenOf as the previous release computes
// it: this file's goldenListing, goldenRecord and goldenOf, run against
// that release's package with the record written out as indented JSON.
// The listing gives the same sample, but for the algorithm versions they
// name. One difference it cannot show: the heavy files of one size are
// ordered by another half of the hash, and its sizes are distinct. The
// rules, estimate and on-demand summary are that release's but for the
// folders set-0 to set-6: it pinned each one-digit folder name to a row
// of its own, where this one reads the digit as a field of one row, which
// holds what the seven rows held (checkJoinedRules, checkJoinedAnswer).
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
	got := goldenOf(t)
	// Compare the encodings: an Example keeps a digest that JSON leaves out.
	wantJSON, gotJSON := sampleJSON(t, want), sampleJSON(t, got)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("differs from the previous release:\n%s", gotJSON)
	}
	checkJoinedRules(t, want.Rules, got.Rules)
	checkJoinedAnswer(t, "estimate", want.Estimate, got.Estimate)
	checkJoinedAnswer(t, "on-demand summary", want.Compute, got.Compute)
}

// sampleJSON encodes r without its rules and answers.
func sampleJSON(t *testing.T, r goldenRecord) []byte {
	t.Helper()
	r.Rules, r.Estimate, r.Compute = nil, nil, nil
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// decodeAny decodes data into a map, failing t where it is no object.
func decodeAny(t *testing.T, data json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// checkJoinedRules checks that got are the previous release's rules prev
// with the seven rows pinned to set-0 to set-6 joined into one that pins
// no folder: the same rule, in the format of this release.
func checkJoinedRules(t *testing.T, prev, got json.RawMessage) {
	t.Helper()
	p, g := decodeAny(t, prev), decodeAny(t, got)
	rows := p["rows"].([]any)
	seen := map[string]bool{}
	var joined any
	for _, row := range rows {
		fixed := row.(map[string]any)["rule"].(map[string]any)["fixed"].([]any)
		digit := fixed[0].(string)
		if len(digit) != 1 || digit < "0" || digit > "6" || seen[digit] {
			t.Fatalf("previous rows pin %q", digit)
		}
		seen[digit] = true
		fixed[0] = ""
		if joined != nil && !reflect.DeepEqual(row, joined) {
			t.Fatalf("previous rows differ beyond their folder: %v and %v", row, joined)
		}
		joined = row
	}
	if len(seen) != 7 {
		t.Fatalf("previous rows pin %v", seen)
	}
	p["rows"], p["distinct"], p["baseline_distinct"], p["format"] = []any{joined}, 1.0, 1.0, float64(RulesFormat)
	if !reflect.DeepEqual(p, g) {
		t.Errorf("rules are not the previous release's joined:\n%s", got)
	}
}

// checkJoinedAnswer checks that got is the previous release's answer prev
// with its seven rows set-N/part-{1}.csv joined into set-{1}/part-{2}.csv
// (joinedRow). The rest of the answer is the same.
func checkJoinedAnswer(t *testing.T, name string, prev, got json.RawMessage) {
	t.Helper()
	p, g := decodeAny(t, prev), decodeAny(t, got)
	want := joinedRow(t, name, p["top"].([]any))
	top := g["top"].([]any)
	if len(top) != 1 {
		t.Fatalf("%s: %d rows", name, len(top))
	}
	// The share and the estimate's covered share are sums of the rows'
	// shares, which a sum in another order rounds otherwise.
	share, _ := want["estimated_file_share"].(float64)
	if got, ok := top[0].(map[string]any)["estimated_file_share"].(float64); ok && math.Abs(got-share) < 1e-9 {
		want["estimated_file_share"] = got
	}
	if !reflect.DeepEqual(top[0], want) {
		gotRow, _ := json.MarshalIndent(top[0], "", "  ")
		wantRow, _ := json.MarshalIndent(want, "", "  ")
		t.Errorf("%s: row\n%s\nis not the previous rows joined:\n%s", name, gotRow, wantRow)
	}

	pc, gc := coveredShare(p), coveredShare(g)
	if pc != nil && gc != nil && math.Abs(pc["covered_file_share"].(float64)-gc["covered_file_share"].(float64)) < 1e-9 {
		pc["covered_file_share"] = gc["covered_file_share"]
	}
	delete(p, "top")
	delete(g, "top")
	p["distinct"] = 1.0
	if !reflect.DeepEqual(p, g) {
		t.Errorf("%s is not the previous release's beyond its rows:\n%s", name, got)
	}
}

// joinedRow is the row an answer of this release gives for the previous
// release's seven rows set-N/part-{1}.csv: one rule that pins no folder,
// their files, sizes and estimated shares added, their three first
// examples, the folder digit a field of the values 0 to 6 with each one's
// files, and the part number a field over all of theirs.
func joinedRow(t *testing.T, name string, rows []any) map[string]any {
	t.Helper()
	if len(rows) != 7 {
		t.Fatalf("%s: %d previous rows", name, len(rows))
	}
	var (
		rule, field     map[string]any
		files, size     float64
		share           float64
		measured, est   bool
		examples        []string
		digits          []any
		distinct        float64
		lo, hi          string
		multiple, whole = false, true
	)
	for _, r := range rows {
		r := r.(map[string]any)
		var n int
		if _, err := fmt.Sscanf(r["template"].(string), "set-%d/part-{1}.csv", &n); err != nil {
			t.Fatalf("%s: previous row %v", name, r["template"])
		}
		rr := r["rule"].(map[string]any)
		rr["fixed"].([]any)[0] = ""
		if rule != nil && !reflect.DeepEqual(rr, rule) {
			t.Fatalf("%s: previous rules differ beyond their folder: %v and %v", name, rr, rule)
		}
		rule = rr
		for _, x := range r["examples"].([]any) {
			examples = append(examples, x.(string))
		}
		if s, ok := r["estimated_file_share"].(float64); ok {
			share, est = share+s, true
		}
		if m, ok := r["measure"].(map[string]any); ok {
			files += m["file_count"].(float64)
			size += m["size_bytes"].(float64)
			measured = true
			digits = append(digits, map[string]any{"value": strconv.Itoa(n), "paths": m["file_count"]})
		}

		f := r["fields"].([]any)[0].(map[string]any)
		if field != nil && (f["type"] != field["type"] || f["name"] != field["name"]) {
			t.Fatalf("%s: previous part numbers %v and %v", name, f, field)
		}
		field = f
		if st, ok := f["statistics"].(map[string]any); ok {
			distinct += st["distinct"].(float64)
			if st["fixed_width"] != 5.0 {
				t.Fatalf("%s: previous part number %v", name, f)
			}
		}
		multiple = multiple || f["multiple"] == true
		whole = whole && f["complete"] == true
		if min, ok := f["min"].(string); ok && (lo == "" || min < lo) {
			lo = min
		}
		if max, ok := f["max"].(string); ok && max > hi {
			hi = max
		}
	}
	slices.Sort(examples)

	// The folder digit was fixed in each previous row, which gave it no
	// field: its type and name are stated, not joined.
	digit := map[string]any{"position": 0.0, "name": nil, "type": "COUNTER"}
	part := map[string]any{"position": 1.0, "name": field["name"], "type": field["type"]}
	row := map[string]any{
		"rule":     rule,
		"template": "set-{1}/part-{2}.csv",
		"group":    1.0, // The only row is the first.
		"fields":   []any{digit, part},
		"examples": []any{examples[0], examples[1], examples[2]},
	}
	if est {
		row["estimated_file_share"] = share
	}
	if !measured {
		return row
	}

	row["measure"] = map[string]any{"file_count": files, "size_bytes": size}
	// The previous rows give the folders 0 to 6 (checkJoinedRules), one
	// digit each, so the digit's range is complete.
	slices.SortFunc(digits, func(a, b any) int {
		a0, b0 := a.(map[string]any), b.(map[string]any)
		return cmp.Or(cmp.Compare(b0["paths"].(float64), a0["paths"].(float64)), strings.Compare(a0["value"].(string), b0["value"].(string)))
	})
	digit["min"], digit["max"], digit["multiple"], digit["complete"] = "0", "6", true, true
	digit["statistics"] = map[string]any{
		"fixed_width":   1.0,
		"distinct":      float64(len(digits)),
		"top":           digits[:5],
		"integer_span":  float64(len(digits)),
		"range_status":  "complete",
		"missing_count": 0.0,
	}
	if distinct <= distinctCap {
		t.Fatalf("%s: %v part numbers, which joinedRow does not count", name, distinct)
	}
	from, _ := strconv.Atoi(lo)
	to, _ := strconv.Atoi(hi)
	span := float64(to - from + 1)
	part["min"], part["max"], part["multiple"], part["complete"] = lo, hi, multiple, whole
	// No two files share a part number, so the rows' numbers add up.
	part["statistics"] = map[string]any{
		"fixed_width":        5.0,
		"distinct_more_than": float64(distinctCap),
		"integer_span":       span,
		"range_status":       "incomplete",
		"missing_count":      span - distinct,
	}
	return row
}

// coveredShare is the estimate of an answer's inference, or nil.
func coveredShare(answer map[string]any) map[string]any {
	inference, _ := answer["inference"].(map[string]any)
	estimate, _ := inference["estimate"].(map[string]any)
	return estimate
}

// goldenListing holds names in folders, file names with a brace, file
// names too long to take part, folder markers and files of unknown size.
// No two sizes are equal, so which files are the largest does not depend
// on the order that breaks a tie.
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
