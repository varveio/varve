// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"testing"

	"github.com/varveio/varve/internal/observation"
)

func TestObservedStateOf(t *testing.T) {
	for _, test := range []struct {
		kind     observation.Kind
		coverage observation.Coverage
		want     ObservedState
	}{
		{"", "", ObservedNever},
		{observation.KindAbsent, observation.CoverageFull, ObservedAbsent},
		{observation.KindDirectory, observation.CoverageTruncated, ObservedTruncated},
		{observation.KindDirectory, observation.CoverageFull, ObservedFull},
	} {
		if got := ObservedStateOf(test.kind, test.coverage); got != test.want {
			t.Errorf("%q, %q: %q, want %q", test.kind, test.coverage, got, test.want)
		}
	}
}
