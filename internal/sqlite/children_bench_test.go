// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/varveio/varve/internal/extid"
)

// BenchmarkNearestRegisteredChildren keeps routine fixtures small. To include
// the 100k/1m cases, run:
//
//	VARVE_BENCH_LARGE_CHILDREN=1 go test ./internal/sqlite -run '^$' -bench '^BenchmarkNearestRegisteredChildren/(flat|nested)/(100000|1000000)$' -benchtime=1x -benchmem
func BenchmarkNearestRegisteredChildren(b *testing.B) {
	counts := []int{2000, 8000, 32000}
	if os.Getenv("VARVE_BENCH_LARGE_CHILDREN") == "1" {
		counts = append(counts, 100000, 1000000)
	}

	for _, layout := range []string{"flat", "nested"} {
		for _, count := range counts {
			b.Run(fmt.Sprintf("%s/%d", layout, count), func(b *testing.B) {
				paths := make([]string, count)
				for index := range paths {
					if layout == "flat" {
						paths[index] = fmt.Sprintf("item-%07d", index)
					} else if index%10 == 0 {
						paths[index] = fmt.Sprintf("group-%07d", index/10)
					} else {
						paths[index] = fmt.Sprintf("group-%07d/child-%d", index/10, index%10)
					}
				}
				store, id := childrenFixture(b, extid.Filesystem, paths)
				want := count
				if layout == "nested" {
					want = count / 10
				}
				b.ReportAllocs()
				b.ResetTimer()
				for index := 0; index < b.N; index++ {
					paths, err := store.ListNearestRegisteredChildren(context.Background(), id, "")
					if err != nil || len(paths) != want {
						b.Fatalf("selection returned %d rows, want %d: %v", len(paths), want, err)
					}
				}
			})
		}
	}
}
