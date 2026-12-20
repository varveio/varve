// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func repeatedFolderFixture(prefix string, siblings, shapes int) []Example {
	out := make([]Example, 0, siblings*shapes)
	for s := range siblings {
		for f := range shapes {
			out = append(out, Example{
				Key:  fmt.Sprintf("%sruns/sample_%s/report_%s.txt", prefix, word(s), word(f)),
				Size: int64(100 + f),
			})
		}
	}
	slices.SortFunc(out, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// TestDifferentialMatrix verifies five execution paths agree on diverse
// listings: Compute (when complete and root-scoped), Learn->Recount,
// serialized Rules->Recount, concurrent CountLane/Fold, and
// EncodeStored/DecodeStored round-trip. Each case asserts its structural
// precondition so fixtures cannot silently become vacuous.
func TestDifferentialMatrix(t *testing.T) {
	ctx := context.Background()

	type matrixCase struct {
		name    string
		prefix  string
		sampleK int // 0 => complete (InferenceSampleK)
		files   []Example
		check   func(t *testing.T, rules *Rules, sum Summary)
	}

	cases := []matrixCase{
		{
			name: "mixed_strided",
			files: func() []Example {
				all := mixedListing()
				var out []Example
				for i := 0; i < len(all); i += 10 {
					out = append(out, all[i])
				}
				return out
			}(),
			check: func(t *testing.T, _ *Rules, sum Summary) {
				if len(sum.Top) < 5 {
					t.Fatalf("expected diverse mixed rows, got %d: %v", len(sum.Top), templates(sum.Top))
				}
			},
		},
		{
			name:  "repeated_folders_with_baseline",
			files: append(repeatedFolderFixture("", 8, 20), Example{Key: "README.md", Size: 512}),
			check: func(t *testing.T, rules *Rules, sum Summary) {
				if len(folderRows(sum)) != 1 || rules.baseline == nil {
					t.Fatalf("precondition failed: folderRows=%d baseline=%v templates=%v",
						len(folderRows(sum)), rules.baseline != nil, templates(sum.Top))
				}
			},
		},
		{
			name: "mixed_timestamps_and_omitted_largest",
			files: func() []Example {
				out := []Example{
					{Key: "ts=!/part-0001.bin", Size: 1000},
					{Key: "ts=!/part-0002.bin", Size: 1000},
					{Key: "ts=2024-01-01T02:00:00Z/part-0001.bin", Size: 1000},
					{Key: "ts=2024-01-01T02:00:00Z/part-0002.bin", Size: 1000},
					{Key: "ts=2024-01-01T1:00:00Z/part-0001.bin", Size: 1000},
					{Key: "ts=2024-01-01T1:00:00Z/part-0002.bin", Size: 1000},
					{Key: "z/" + strings.Repeat("q", TemplateKeyBytes) + ".bin", Size: 2000},
					{Key: "a/" + strings.Repeat("p", TemplateKeyBytes) + ".bin", Size: 2000},
				}
				slices.SortFunc(out, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
				return out
			}(),
			check: func(t *testing.T, _ *Rules, sum Summary) {
				if len(sum.Largest) < 2 || sum.Largest[0].Key != "" || sum.Largest[1].Key != "" {
					t.Fatalf("precondition failed: expected two omitted largest entries, got %+v", sum.Largest)
				}
			},
		},
		{
			name: "genomics_sidecars",
			files: func() []Example {
				var out []Example
				prefixes := []string{"HG", "NA", "ERR"}
				pops := []string{"GBR", "CEU", "YRI"}
				for i := range 24 {
					base := fmt.Sprintf("alignments/%s%05d.%s.final.cram", prefixes[i%len(prefixes)], i+1, pops[i%len(pops)])
					out = append(out, Example{Key: base, Size: 50000}, Example{Key: base + ".crai", Size: 500})
				}
				slices.SortFunc(out, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
				return out
			}(),
			check: func(t *testing.T, _ *Rules, sum Summary) {
				if len(sum.Top) != 2 || sum.Top[0].Group != sum.Top[1].Group {
					t.Fatalf("precondition failed: expected grouped .cram/.crai pair, got %v", templates(sum.Top))
				}
			},
		},
		{
			name:    "sampled_incomplete",
			sampleK: 512,
			files: func() []Example {
				var out []Example
				for i := range 1500 {
					out = append(out, Example{Key: fmt.Sprintf("logs/2026-01-%02d/part-%05d.parquet", 1+i%28, i), Size: int64(100 + i)})
				}
				slices.SortFunc(out, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
				return out
			}(),
			check: func(t *testing.T, _ *Rules, sum Summary) {
				if !slices.Contains(sum.Inference.Reasons, "sample_limit") {
					t.Fatalf("precondition failed: expected sample_limit cap reason, got %v", sum.Inference.Reasons)
				}
			},
		},
		{
			name:   "prefix_scope",
			prefix: "tenant/",
			files:  repeatedFolderFixture("tenant/", 8, 20),
			check: func(t *testing.T, rules *Rules, sum Summary) {
				if len(folderRows(sum)) != 1 || rules.baseline == nil {
					t.Fatalf("precondition failed: scoped folderRows=%d baseline=%v", len(folderRows(sum)), rules.baseline != nil)
				}
			},
		},
		{
			name: "unknown_length",
			files: func() []Example {
				var out []Example
				for i := range 30 {
					size := int64(100 + i)
					if i%5 == 0 {
						size = UnknownLength
					}
					out = append(out, Example{Key: fmt.Sprintf("items/file-%03d.bin", i), Size: size})
				}
				slices.SortFunc(out, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
				return out
			}(),
			check: func(t *testing.T, _ *Rules, sum Summary) {
				if !sum.Total.Partial() {
					t.Fatalf("precondition failed: expected partial UnknownLength total, got %+v", sum.Total)
				}
			},
		},
		{
			name:  "overlap_falls_back_to_baseline",
			files: overlapListing(),
			check: func(t *testing.T, rules *Rules, sum Summary) {
				if rules.baseline == nil || len(folderRows(sum)) != 0 {
					t.Fatalf("precondition failed: expected learned folder rule with baseline fallback on recount, got baseline=%v folderRows=%d templates=%v",
						rules.baseline != nil, len(folderRows(sum)), templates(sum.Top))
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			slices.SortFunc(tc.files, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })
			scan := fromRows(tc.files)

			limit := InferenceSampleK
			if tc.sampleK > 0 {
				limit = tc.sampleK
			}
			s := NewSampler(limit)
			for _, f := range tc.files {
				if err := s.Add(f.Key, f.Size); err != nil {
					t.Fatal(err)
				}
			}
			rules, err := Learn(ctx, s, tc.prefix)
			if err != nil {
				t.Fatalf("Learn: %v", err)
			}
			rec, err := rules.Recount(ctx, scan, int64(len(tc.files)))
			if err != nil {
				t.Fatalf("Recount: %v", err)
			}
			tc.check(t, rules, rec)

			// 1. Direct Compute parity (when root-scoped and default sampleK).
			if tc.prefix == "" && tc.sampleK == 0 {
				comp, err := Compute(ctx, scan)
				if err != nil {
					t.Fatalf("Compute: %v", err)
				}
				if got, want := everything(t, rec), everything(t, comp); got != want {
					t.Fatalf("Learn->Recount != Compute:\n got %s\nwant %s", got, want)
				}
			}

			// 2. Serialized Rules JSON -> Unmarshal -> Recount parity.
			rawRules, err := json.Marshal(rules)
			if err != nil {
				t.Fatalf("Marshal Rules: %v", err)
			}
			var loaded Rules
			if err := json.Unmarshal(rawRules, &loaded); err != nil {
				t.Fatalf("Unmarshal Rules: %v", err)
			}
			if !rules.Equal(&loaded) {
				t.Fatalf("loaded Rules not Equal to learned Rules")
			}
			recLoaded, err := loaded.Recount(ctx, scan, int64(len(tc.files)))
			if err != nil {
				t.Fatalf("loaded Recount: %v", err)
			}
			if got, want := everything(t, recLoaded), everything(t, rec); got != want {
				t.Fatalf("serialized Rules Recount != Recount:\n got %s\nwant %s", got, want)
			}

			// 3. Concurrent CountLane / Fold parity.
			parSum := countOnLanes(t, &loaded, exampleFiles(tc.files), 4, 17)
			if got, want := everything(t, parSum), everything(t, rec); got != want {
				t.Fatalf("parallel CountLane != Recount:\n got %s\nwant %s", got, want)
			}

			// 4. EncodeStored -> DecodeStored round-trip + WriteTable parity.
			storedRaw, err := EncodeStored(rec)
			if err != nil {
				t.Fatalf("EncodeStored: %v", err)
			}
			decoded, err := DecodeStored(storedRaw)
			if err != nil {
				t.Fatalf("DecodeStored: %v", err)
			}
			reStored, err := EncodeStored(decoded)
			if err != nil {
				t.Fatalf("re-EncodeStored: %v", err)
			}
			if string(reStored) != string(storedRaw) {
				t.Fatalf("stored round-trip differs:\n got %s\nwant %s", reStored, storedRaw)
			}
			var t1, t2 strings.Builder
			if err := WriteTable(&t1, rec, "fixture:", "fixture", TableOptions{View: ViewLayouts}); err != nil {
				t.Fatal(err)
			}
			if err := WriteTable(&t2, decoded, "fixture:", "fixture", TableOptions{View: ViewLayouts}); err != nil {
				t.Fatal(err)
			}
			if t1.String() != t2.String() {
				t.Fatalf("WriteTable(DecodeStored) != WriteTable(Recount):\n got:\n%s\nwant:\n%s", t2.String(), t1.String())
			}
		})
	}
}

func TestFolderWorkDiagnostics(t *testing.T) {
	ctx := context.Background()
	files := repeatedFolderFixture("", 8, 20)
	s := NewSampler(InferenceSampleK)
	for _, x := range files {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}

	rules, stats, err := learnWithWork(ctx, s, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if rules.baseline == nil {
		t.Fatal("precondition failed: expected repeated folder admission with baseline")
	}
	if stats.Done <= 0 || stats.Exhausted || stats.Limit != folderWorkLimit || stats.ExhaustedAt != "" {
		t.Fatalf("unexpected default folderWorkStats: %+v", stats)
	}

	noFolders, noStats, err := learnWithWork(ctx, s, "", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if noFolders.baseline != nil || noStats.Done != 0 {
		t.Fatalf("disableFolders left baseline=%v done=%d", noFolders.baseline != nil, noStats.Done)
	}
	for _, m := range noFolders.models {
		if m.folder != nil {
			t.Fatalf("disableFolders emitted folder model %+v", m.folder)
		}
	}
}

func TestFolderWorkExhaustionStage(t *testing.T) {
	ctx := context.Background()
	files := repeatedFolderFixture("", 8, 20)
	s := NewSampler(InferenceSampleK)
	for _, x := range files {
		if err := s.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}

	_, stats, err := learnWithWork(ctx, s, "", 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if !stats.Exhausted || stats.ExhaustedAt != workStageRead || stats.Limit != 10 {
		t.Fatalf("tight budget stats = %+v, want Exhausted=true ExhaustedAt=%q Limit=10", stats, workStageRead)
	}
}
