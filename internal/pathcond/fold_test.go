// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import "testing"

func TestFoldASCII(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"", ""},
		{"abc-123_/", "abc-123_/"},
		{"AZaz09", "azaz09"},
		{"Data/ÉCOLE/ÜBER", "data/École/Über"},
	} {
		if got := FoldASCII(tc.in); got != tc.want {
			t.Errorf("FoldASCII(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
