// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"math"
	"testing"
)

// Each literal table name occurs once. Even if it wins a row in discovery,
// the estimate can credit only that one file. No other tenant has the table.
func TestEstimateDoesNotExpandDiscoveryHits(t *testing.T) {
	const files = 10000
	s := NewSampler(256)
	for i := range files {
		if err := s.Add(fmt.Sprintf("tenant=%05d/table-zz%s.parquet", i, word(i)), 1); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Learn(t.Context(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	result, err := r.Summarize(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Top) != TemplateMaxRows {
		t.Fatalf("got %d rows, want %d", len(result.Top), TemplateMaxRows)
	}
	for _, row := range result.Top {
		if *row.Share != 1.0/files {
			t.Errorf("%s represents %.2f files, want one", row.Template, *row.Share*files)
		}
	}
	estimate := result.Inference.Estimate
	if math.Abs(estimate.Covered-float64(len(result.Top))/files) > 1e-12 {
		t.Errorf("got %.3f%% coverage, want %.3f%%", 100*estimate.Covered, 100*float64(len(result.Top))/files)
	}
}

func BenchmarkStoredEstimate(b *testing.B) {
	for _, limit := range []int{256, 4096} {
		b.Run(fmt.Sprint(limit), func(b *testing.B) {
			s := NewSampler(limit)
			for i := range 50000 {
				if err := s.Add(fmt.Sprintf("tenant=%05d/table-zz%s.parquet", i/1000, word(i%1000)), 1); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				r, err := Learn(b.Context(), s, "")
				if err != nil {
					b.Fatal(err)
				}
				if _, err = r.Summarize(b.Context(), s); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
