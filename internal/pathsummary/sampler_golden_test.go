// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/sampler/main.json is goldenOf as the previous release computes
// it: this file's goldenListing, goldenRecord and goldenOf, run against
// that release's package with the record written out as indented JSON.
// The listing gives the same sample, rules, estimate and on-demand summary,
// but for the algorithm versions they name. One difference it cannot
// show: the heavy files of one size are ordered by another half of the
// hash, and its sizes are distinct.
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

// Whole keys and names that a prefix makes eligible split the slots evenly
// when both are many, and either lends the other the slots it leaves
// unused, whichever arrives first and however the files are merged.
