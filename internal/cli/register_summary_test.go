// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func TestObservationSummaryDirectory(t *testing.T) {
	size := int64(4194304)
	for _, tc := range []struct {
		coverage apiv1.Coverage
		want     string
	}{
		{apiv1.CoverageTruncated, "at least 2 files, 4.0 MiB"},
		{apiv1.CoverageFull, "2 files, 4.0 MiB"},
	} {
		t.Run(string(tc.coverage), func(t *testing.T) {
			observation := &apiv1.Observation{
				Kind:     apiv1.ObservedKindDirectory,
				Coverage: tc.coverage,
				Subtree:  &apiv1.SubtreeFacts{FileCount: 2, SizeBytes: &size},
			}

			if got := observationSummary(observation, false); got != tc.want {
				t.Errorf("observationSummary() = %q, want %q", got, tc.want)
			}
		})
	}
}
