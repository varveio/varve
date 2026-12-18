// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"math"
	"testing"
)

// When the largest files tie, taking the first 32 in uniform priority
// order removes almost every backup from measurement. Vary the scope to
// exercise independent samples of the same file mix.
func TestEstimateTiedLargestFiles(t *testing.T) {
	const scopes = 8
	var sum float64
	for scope := range scopes {
		prefix := fmt.Sprintf("scope-%03d/", scope)
		s := NewSampler(256)
		for i := range 10000 {
			name, size := "logs/log-", int64(1)
			if i%10 == 0 {
				name, size = "backup/data-", 1024
			}
			if err := s.Add(fmt.Sprintf("%s%s%08d.csv", prefix, name, i), size); err != nil {
				t.Fatal(err)
			}
		}
		r, err := Learn(t.Context(), s, prefix)
		if err != nil {
			t.Fatal(err)
		}
		result, err := r.Summarize(t.Context(), s)
		if err != nil {
			t.Fatal(err)
		}
		sum += *rowOf(t, result, "backup/data-{1}.csv").Share
	}
	if mean := sum / scopes; math.Abs(mean-0.1) > 0.04 {
		t.Fatalf("mean backup share %.2f%%, want about 10%%", 100*mean)
	}
}

// A table and its index each occur once. Their discovery weights may be
// large, but neither is a repeated suffix. Folding them could admit more
// groups than the display allows.
func TestEstimateSingletonSuffixes(t *testing.T) {
	var files []file
	for i := range 2000 {
		key := fmt.Sprintf("salt000/tenant=%05d/table-zz%s.bam", i, word(i))
		files = append(files, file{key, 1}, file{key + ".bai", 1})
	}
	s, _ := estimateOf(t, files, 256)
	if len(s.Top) != TemplateMaxRows {
		t.Fatalf("got %d rows of single files, want %d", len(s.Top), TemplateMaxRows)
	}
	for _, row := range s.Top {
		if *row.Share != 1.0/4000 {
			t.Fatalf("row %s represents %.2f files, want one", row.Template, *row.Share*4000)
		}
	}
}

// Four common suffixes fill the first group. For these scopes discovery
// sees one hit each for one or two more suffixes. Measurement can bring
// them together in a second group, but cannot admit another winner.
func TestEstimateSuffixGroupLimit(t *testing.T) {
	for _, tc := range []struct {
		scope string
		extra int
	}{{"salt003", 1}, {"salt004", 2}} {
		var files []file
		for j, suffix := range []string{"foo", "bar", "baz", "zip", "pdf", "txt"} {
			n := 500
			if j >= 4 {
				n = 20
			}
			for i := range n {
				key := fmt.Sprintf("%s/tenant=%05d/report.%s", tc.scope, i, suffix)
				files = append(files, file{key, 1})
			}
		}
		for i := range 1000 {
			key := fmt.Sprintf("%s/tenant=%05d/table-zz%s.bam", tc.scope, i, word(i))
			files = append(files, file{key, 1})
		}
		s, _ := estimateOf(t, files, 256)
		groups := shownGroups(s.Top)
		if len(s.Top) != TemplateMaxRows+3 || len(groups) != TemplateMaxRows+1-tc.extra || len(groups[0]) != 4 || len(groups[1]) != tc.extra {
			t.Errorf("%s: got %d rows in groups %v", tc.scope, len(s.Top), groups)
		}
		for _, suffix := range []string{"txt", "pdf"}[:tc.extra] {
			row := rowOf(t, s, tc.scope+"/tenant={1}/report."+suffix)
			if row.Group != 2 || *row.Share*float64(len(files)) <= 1 {
				t.Errorf("%s: group %d, share %f", row.Template, row.Group, *row.Share)
			}
		}
	}
}

// Only a held-out name changes. It disproves HEX_ID for the folded pair,
// but must neither split that pair nor displace a row at the group limit.
func TestEstimateHeldOutFieldType(t *testing.T) {
	sample := func(last string) Summary {
		var files []file
		for i := range 500 {
			for _, format := range []string{"part-aaaa%04x.bin", "part-aaaa%04x.idx", "copy-aaaa%04x.bin"} {
				files = append(files, file{"salt008/" + fmt.Sprintf(format, i), 1})
			}
		}
		for i := range 1000 {
			files = append(files, file{fmt.Sprintf("salt008/tenant=%05d/table-zz%s.bam", i, word(i)), 1})
		}
		s, _ := estimateOf(t, append(files, file{"salt008/" + last, 1}), 256)
		return s
	}
	hex, mixed := sample("part-aaaaaa82.bin"), sample("part-01.bin")
	if len(hex.Top) != TemplateMaxRows+1 || len(mixed.Top) != len(hex.Top) {
		t.Fatalf("got %d and %d rows", len(hex.Top), len(mixed.Top))
	}
	for i, row := range hex.Top {
		other := mixed.Top[i]
		if row.Template != other.Template || row.Group != other.Group || *row.Share != *other.Share {
			t.Fatalf("measurement changed winner or share for %s", row.Template)
		}
	}
	data, err := EncodeStored(mixed)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := DecodeStored(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range []string{"salt008/part-{1}.bin", "salt008/part-{1}.idx", "salt008/copy-{1}.bin"} {
		if got := rowOf(t, hex, template).Fields[0].Type; got != "HEX_ID" {
			t.Fatalf("%s: control type %s", template, got)
		}
		want := "VAR"
		if template == "salt008/copy-{1}.bin" {
			want = "HEX_ID"
		}
		for _, s := range []Summary{mixed, stored} {
			if got := rowOf(t, s, template).Fields[0].Type; got != want {
				t.Errorf("%s: got %s, want %s", template, got, want)
			}
		}
	}
}
