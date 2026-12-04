// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"slices"
	"testing"
)

func TestDiscoveryBackfillsAfterTitleCollisions(t *testing.T) {
	var items sampleHeap
	add := func(key string) {
		items = append(items, sampleItem{x: Example{Key: key, Size: 1}, measure: Measure{Count: 1, Size: 1}})
	}
	for i := range 20 {
		for _, stem := range []string{"10000/10000", "10001/10001", "2024-01-01/2024-01-01", "2024-01-02/2024-01-02"} {
			for range 2 {
				add(fmt.Sprintf("%s/x%c", stem, 'a'+i))
			}
		}
	}
	for i := range 60 {
		for n := range 2 {
			add(fmt.Sprintf("safe/run-%02d.%c%c", n, 'a'+i/26, 'a'+i%26))
		}
	}

	reasons := map[string]bool{}
	models, _ := discoverSample(items, reasons)
	if len(models) != FrozenRouteLimit {
		t.Fatalf("got %d models, reasons %v", len(models), reasons)
	}
	if !slices.ContainsFunc(models, func(m *model) bool { return len(m.alternatives) > 0 }) {
		t.Fatal("no collision was unioned")
	}
}
