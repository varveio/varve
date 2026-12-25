// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
)

// TestRecordedReadsKeepAGiBOfKeyIndexes pins the number that
// api/v1/spec/api/commitInventory-checks.md#what-the-server-reads gives for
// each later read of a listing kept in place. A host's lower one applies.
func TestRecordedReadsKeepAGiBOfKeyIndexes(t *testing.T) {
	for name, test := range map[string]struct {
		limits *settings
		want   int64
	}{
		"no settings":          {nil, 1_073_741_824},
		"a host with none":     {&settings{}, 1_073_741_824},
		"a host with a lower":  {&settings{datasets: seekparquet.Limits{IndexMemory: 1000}}, 1000},
		"a host with a higher": {&settings{datasets: seekparquet.Limits{IndexMemory: 2 << 30}}, 1_073_741_824},
	} {
		t.Run(name, func(t *testing.T) {
			if got := test.limits.recordedReads().Limits.IndexMemory; got != test.want {
				t.Errorf("IndexMemory = %d, want %d", got, test.want)
			}
			if got := (&inventoryBrowser{limits: test.limits}).recordedReads().Limits.IndexMemory; got != test.want {
				t.Errorf("a browser's IndexMemory = %d, want %d", got, test.want)
			}
		})
	}
}
