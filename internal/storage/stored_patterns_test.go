// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/pathshape"
)

// A summary kept in the record and loaded again renders as it did and
// encodes as it did, for counted summaries and estimates alike.
func TestStoredPatternsRoundTrip(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		files []pathshape.Entry
	}{
		{
			name:  "repeating-folders-and-sidecars",
			files: storedPatternsFixture(),
		},
		{
			name: "abstaining-mixed",
			files: []pathshape.Entry{
				{Path: "README.md", Size: 200},
				{Path: "alpha.txt", Size: 100},
				{Path: "beta/gamma.json", Size: 300},
				{Path: "delta/epsilon/zeta.bin", Size: pathshape.UnknownLength},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			counted, err := pathshape.Compute(ctx, pathshape.FromSlice(tc.files))
			if err != nil {
				t.Fatal(err)
			}
			counted.NextPrefix = "grid/deeper/"
			sampler := pathshape.NewSampler(64)
			for _, f := range tc.files {
				if err := sampler.Add(f.Path, f.Size); err != nil {
					t.Fatal(err)
				}
			}
			rules, err := pathshape.Learn(ctx, sampler, "")
			if err != nil {
				t.Fatal(err)
			}
			estimated, err := rules.Summarize(ctx, sampler)
			if err != nil {
				t.Fatal(err)
			}

			for _, summary := range []pathshape.Summary{counted, estimated} {
				data, err := EncodeStoredPatterns(summary)
				if err != nil {
					t.Fatal(err)
				}
				loaded, err := DecodeStoredPatterns(data)
				if err != nil {
					t.Fatal(err)
				}
				again, err := EncodeStoredPatterns(loaded)
				if err != nil || !bytes.Equal(again, data) {
					t.Fatalf("encodes otherwise once loaded:\n%s\n%s", again, data)
				}
				if summary.Inference.Estimate != nil {
					// The record keeps the rules apart.
					want := summary
					want.Top = slices.Clone(summary.Top)
					for i := range want.Top {
						want.Top[i].Rule = nil
					}
					wantJSON, err := json.Marshal(want)
					if err != nil {
						t.Fatal(err)
					}
					gotJSON, err := json.Marshal(loaded)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(gotJSON, wantJSON) {
						t.Fatalf("estimate loads otherwise:\ngot:  %s\nwant: %s", gotJSON, wantJSON)
					}
					continue
				}
				for _, options := range []pathshape.TableOptions{{NextCommand: strings.ToUpper}, {Values: true, Full: true, NextCommand: strings.ToUpper}} {
					var want, got bytes.Buffer
					if err := pathshape.WriteTable(&want, summary, "x", "fixture", options); err != nil {
						t.Fatal(err)
					}
					if err := pathshape.WriteTable(&got, loaded, "x", "fixture", options); err != nil {
						t.Fatal(err)
					}
					if got.String() != want.String() {
						t.Fatalf("renders otherwise once loaded:\n%s\n%s", got.String(), want.String())
					}
					for _, claim := range []string{"118 of 120 possible combinations", " missing: 07", "1 name not compared", "Next: GRID/DEEPER/"} {
						if options.Full && !summary.Abstain && !strings.Contains(got.String(), claim) {
							t.Errorf("no %q in\n%s", claim, got.String())
						}
					}
				}
			}
		})
	}
}

func TestStoredPatternsRefusalsAndUpgrade(t *testing.T) {
	if _, err := EncodeStoredPatterns(pathshape.Summary{OnDisk: true}); err == nil {
		t.Fatal("expected EncodeStoredPatterns to refuse Filesystem summary")
	}
	if _, err := DecodeStoredPatterns([]byte(`{"format":99}`)); err == nil {
		t.Fatal("expected DecodeStoredPatterns to refuse unknown format")
	}
	if _, err := DecodeStoredPatterns([]byte(`not json`)); err == nil {
		t.Fatal("expected DecodeStoredPatterns to refuse invalid JSON")
	}

	// Older counted summaries with capped folders gain folder_overlap on load.
	raw, err := EncodeStoredPatterns(pathshape.Summary{
		Version:       "sample-frozen-9",
		FoldersCapped: true,
		Top:           []pathshape.Row{{Template: "a/{1}.bin"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := DecodeStoredPatterns(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Inference.Capped || !slices.Contains(loaded.Inference.Reasons, pathshape.ReasonFolderOverlap) {
		t.Fatalf("expected folder_overlap cap on older version, got %+v", loaded.Inference)
	}
	if loaded.Top[0].Fields == nil {
		t.Fatal("expected non-nil Fields slice after decode")
	}
}

func storedPatternsFixture() []pathshape.Entry {
	var files []pathshape.Entry
	files = append(files,
		pathshape.Entry{Path: "README.md", Size: 512},
		pathshape.Entry{Path: "notes.txt", Size: 256},
	)
	for subject := 1; subject <= 25; subject++ {
		dir := fmt.Sprintf("sub-%03d/", subject)
		files = append(files,
			pathshape.Entry{Path: dir + fmt.Sprintf("sample_%03d.cram", subject), Size: int64(10000 + subject*100)},
			pathshape.Entry{Path: dir + fmt.Sprintf("sample_%03d.cram.crai", subject), Size: int64(200 + subject)},
			pathshape.Entry{Path: dir + "qc/metrics_20260101.tsv", Size: 4096},
		)
	}
	for i := 1; i <= 40; i++ {
		files = append(files, pathshape.Entry{
			Path: fmt.Sprintf("shards/part-%05d.parquet", i),
			Size: int64(50000 + i*17),
		})
	}
	// An uncovered branch with heterogeneous files exercises UncoveredBranches.
	for i := 1; i <= 12; i++ {
		files = append(files, pathshape.Entry{
			Path: fmt.Sprintf("misc/%s_%d.dat", strings.Repeat("x", i%4+1), i),
			Size: 100000,
		})
	}
	// A grid that lacks two files, a number that lacks one, a folder marker
	// and a name that is compared with no pattern.
	for run := range 10 {
		for step := range 12 {
			if step == 3 && run < 2 {
				continue
			}
			files = append(files, pathshape.Entry{Path: fmt.Sprintf("grid/run-{%02d}/step-%02d.bin", run, step), Size: 90000})
		}
	}
	for i := 1; i <= 15; i++ {
		if i != 7 {
			files = append(files, pathshape.Entry{Path: fmt.Sprintf("chapters/ch-%02d.md", i), Size: 3000})
		}
	}
	files = append(files, pathshape.Entry{Path: "grid/", Size: 0}, pathshape.Entry{Path: "long/" + strings.Repeat("y", 1100), Size: 1})
	return files
}

// testdata/stored/capped-folder-marker.json is what the analysis of the
// previous release (sample-frozen-8) stored for a/, a folder marker of
// 0 bytes, beside d00/item to d31/item of 4 KiB each. That analysis did
// not look for folders that direct counts too, so its capped folders give
// no remainder.
func TestEarlierStoredFoldersGiveNoRemainder(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "stored", "capped-folder-marker.json"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := DecodeStoredPatterns(data)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Inference.Capped || !slices.Contains(s.Inference.Reasons, pathshape.ReasonFolderOverlap) {
		t.Fatalf("inference %+v", s.Inference)
	}
	for _, all := range []bool{false, true} {
		var out strings.Builder
		if err := pathshape.WriteTable(&out, s, "archive:", "now", pathshape.TableOptions{Full: all}); err != nil {
			t.Fatal(err)
		}
		report := out.String()
		if strings.Contains(report, "other folders") || strings.Contains(report, "directly in this folder") {
			t.Errorf("all=%v: report:\n%s", all, report)
		}
	}
}
