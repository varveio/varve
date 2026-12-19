// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// testdata/sampler/main.json is goldenOf as the previous release computes
// it: this file's goldenListing, goldenRecord and goldenOf, run against
// that release's package with the record written out as indented JSON.
// The listing gives the same sample. One difference it cannot show: the
// heavy files of one size are ordered by another half of the hash, and
// its sizes are distinct. The rules and answers differ: the previous
// release pinned each folder set-0 to set-6 to a row of its own
// (TestOneDigitFoldersOfThePreviousReleaseAreOneRow).
func TestSamplerMatchesThePreviousRelease(t *testing.T) {
	if got, want := sampleJSON(t, goldenOf(t)), sampleJSON(t, previousRecord(t)); !bytes.Equal(got, want) {
		t.Fatalf("differs from the previous release:\n%s", got)
	}
}

// testdata/sampler/answers.json is the rules, estimate and on-demand
// summary that goldenOf gives in this release.
func TestSamplerRulesAndAnswers(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "sampler", "answers.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := answersJSON(t, goldenOf(t)); !bytes.Equal(got, bytes.TrimSpace(want)) {
		t.Fatalf("rules and answers differ from testdata/sampler/answers.json:\n%s", got)
	}
}

// Outside its rows, what the sample stands for and what a count measures
// are the previous release's: the estimate's eligible files, heaviest
// files, uniform sample and covered share, to a rounding error, and
// Compute's totals, immediate folders, largest files and abstention.
func TestSamplerAnswersOutsideTheRowsAreThePreviousRelease(t *testing.T) {
	type estimate struct {
		Inference struct {
			Estimate struct {
				Eligible int64   `json:"eligible_file_count"`
				Heavy    int64   `json:"largest_file_count"`
				Uniform  int64   `json:"uniform_sample_size"`
				Covered  float64 `json:"covered_file_share"`
			} `json:"estimate"`
		} `json:"inference"`
	}
	type compute struct {
		Totals  any  `json:"descriptive_totals"`
		Folders any  `json:"immediate_folders"`
		Largest any  `json:"largest_files"`
		Abstain bool `json:"abstain"`
	}
	prev, got := previousRecord(t), goldenOf(t)
	var prevEstimate, gotEstimate estimate
	var prevCompute, gotCompute compute
	for _, x := range []struct {
		data json.RawMessage
		into any
	}{{prev.Estimate, &prevEstimate}, {got.Estimate, &gotEstimate}, {prev.Compute, &prevCompute}, {got.Compute, &gotCompute}} {
		if err := json.Unmarshal(x.data, x.into); err != nil {
			t.Fatal(err)
		}
	}
	p, g := prevEstimate.Inference.Estimate, gotEstimate.Inference.Estimate
	if p.Eligible != g.Eligible || p.Heavy != g.Heavy || p.Uniform != g.Uniform || math.Abs(p.Covered-g.Covered) > 1e-9 {
		t.Fatalf("estimate %+v, previous release %+v", g, p)
	}
	if !reflect.DeepEqual(prevCompute, gotCompute) {
		t.Fatalf("compute %+v, previous release %+v", gotCompute, prevCompute)
	}
}

// The previous release pinned each one-digit folder set-0 to set-6 to a
// row of its own; this one reads the digit as a field of one row, which
// holds the files and bytes of the seven.
func TestOneDigitFoldersOfThePreviousReleaseAreOneRow(t *testing.T) {
	type answer struct {
		Top []struct {
			Template string `json:"template"`
			Measure  struct {
				Files int64 `json:"file_count"`
				Bytes int64 `json:"size_bytes"`
			} `json:"measure"`
		} `json:"top"`
	}
	var prev, got answer
	if err := json.Unmarshal(previousRecord(t).Compute, &prev); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(goldenOf(t).Compute, &got); err != nil {
		t.Fatal(err)
	}
	var files, size int64
	for _, row := range prev.Top {
		files, size = files+row.Measure.Files, size+row.Measure.Bytes
	}
	if len(prev.Top) != 7 || len(got.Top) != 1 || got.Top[0].Template != "set-{1}/part-{2}.csv" || got.Top[0].Measure.Files != files || got.Top[0].Measure.Bytes != size {
		t.Fatalf("previous rows %+v, of %d files and %d bytes; rows %+v", prev.Top, files, size, got.Top)
	}
}

// previousRecord is testdata/sampler/main.json with this release's
// algorithm versions.
func previousRecord(t *testing.T) goldenRecord {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "sampler", "main.json"))
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.ReplaceAll(data, []byte("sample-frozen-8"), []byte(countVersion))
	data = bytes.ReplaceAll(data, []byte("sample-estimate-1"), []byte(estimateVersion))
	var r goldenRecord
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// sampleJSON encodes r without its rules and answers. Encodings are
// compared, as an Example keeps a digest that JSON leaves out.
func sampleJSON(t *testing.T, r goldenRecord) []byte {
	t.Helper()
	r.Rules, r.Estimate, r.Compute = nil, nil, nil
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// answersJSON encodes the rules and answers of r.
func answersJSON(t *testing.T, r goldenRecord) []byte {
	t.Helper()
	data, err := json.MarshalIndent(struct{ Rules, Estimate, Compute json.RawMessage }{r.Rules, r.Estimate, r.Compute}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return data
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
		Files: state.Files, Eligible: state.Eligible, Unnamed: state.Unnamed, Reasons: state.Reasons, Largest: largestExamples(state.Largest)}
	if r.Rules, err = json.Marshal(rules); err != nil {
		t.Fatal(err)
	}
	r.Estimate, r.Compute = json.RawMessage(encode(t, estimate)), json.RawMessage(encode(t, computed))
	return r
}
