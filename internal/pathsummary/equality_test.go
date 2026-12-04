// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestRecountJointEquality(t *testing.T) {
	var rows []Example
	for i := range 16 {
		for _, ext := range []string{"bam", "bam.bai"} {
			j := i
			if ext == "bam.bai" && i >= 14 {
				j = 29 - i // Swap the last two spellings, preserving both marginal histograms.
			}
			rows = append(rows, Example{Key: fmt.Sprintf("sub-%02d/func/sub-%02d.%s", i+1, j+1, ext), Size: 1})
		}
	}
	for range 2 {
		slices.Reverse(rows)
		r, err := Compute(context.Background(), fromRows(rows))
		if err != nil || len(r.Top) != 2 || len(TableGroups(r.Top)) != 2 {
			t.Fatalf("distinct equality contracts must stay visible: %v %+v", err, r.Top)
		}
		for _, row := range r.Top {
			bam := strings.HasSuffix(row.Template, ".bam")
			want := "sub-{01..16}/func/sub-{01..16}.bam.bai"
			if bam {
				want = "sub-{A=01..16}/func/sub-{=A}.bam"
			}
			if row.Display() != want {
				t.Errorf("got %q, want %q", row.Display(), want)
			}
			wire, err := json.Marshal(row.Fields[1])
			if err != nil || strings.Contains(string(wire), `"same_as_field":1`) != bam {
				t.Errorf("unexpected field relation in %s (%v)", wire, err)
			}
		}
	}
}

func TestUnseenMismatchDisprovesEquality(t *testing.T) {
	const mismatch = "sub-00000/sub-00001.bin"
	cutoff := sha256.Sum256([]byte(mismatch))
	rows := make([]Example, 0, InferenceSampleK+1)
	for n := 10; len(rows) < InferenceSampleK; n++ {
		key := fmt.Sprintf("sub-%05d/sub-%05d.bin", n, n)
		hash := sha256.Sum256([]byte(key))
		if bytes.Compare(hash[:], cutoff[:]) < 0 {
			rows = append(rows, Example{Key: key, Size: 2})
		}
	}

	// Every training name precedes the mismatching key by hash and size priority.
	rows = append(rows, Example{Key: mismatch, Size: 1})

	r, err := Compute(context.Background(), fromRows(rows))
	if err != nil || len(r.Top) != 1 || *r.Inference.SampleSize != InferenceSampleK {
		t.Fatalf("expected one sampled rule: %v %+v", err, r.Inference)
	}
	row := r.Top[0]
	if row.Measure.Count != int64(len(rows)) || len(row.Fields) != 2 || row.Fields[1].SameAsField != 0 {
		t.Fatalf("unseen mismatch must belong to the row and disprove equality: %+v", row)
	}
}

func TestShardDisplaysObservedValues(t *testing.T) {
	var rows []Example
	for _, shard := range []string{"a1", "b2", "c3", "d4"} {
		rows = append(rows, Example{Key: shard + "/data.bin", Size: 1})
	}
	r, err := Compute(context.Background(), fromRows(rows))
	if err != nil || len(r.Top) != 1 || r.Top[0].Template != "{1}/data.bin" || r.Top[0].Display() != "{a1,b2,c3,d4}/data.bin" {
		t.Fatalf("unreadable shard: %v %+v", err, r.Top)
	}

	for _, shard := range []string{"e5", "f6"} {
		rows = append(rows, Example{Key: shard + "/data.bin", Size: 1})
	}
	r, err = Compute(context.Background(), fromRows(rows))
	if err != nil || len(r.Top) != 1 || r.Top[0].Display() != "{hex}/data.bin" {
		t.Fatalf("unlabeled cardinality: %v %+v", err, r.Top)
	}
}
