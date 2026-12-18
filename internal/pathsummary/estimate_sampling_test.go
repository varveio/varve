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
