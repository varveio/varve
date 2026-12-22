// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import "testing"

// TestCurrentProfileFormat reads as current exactly the form a writer
// stores, ProfileVersion by ProfileProducer, and no other.
func TestCurrentProfileFormat(t *testing.T) {
	tests := []struct {
		name     string
		version  int64
		producer string
		want     bool
	}{
		{"the form a writer stores", ProfileVersion, ProfileProducer, true},
		{"an older version", ProfileVersion - 1, ProfileProducer, false},
		{"a newer version", ProfileVersion + 1, ProfileProducer, false},
		{"another producer", ProfileVersion, "other", false},
		{"no producer", ProfileVersion, "", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := CurrentProfileFormat(test.version, test.producer); got != test.want {
				t.Fatalf("CurrentProfileFormat(%d, %q) = %v, want %v", test.version, test.producer, got, test.want)
			}
		})
	}
}
