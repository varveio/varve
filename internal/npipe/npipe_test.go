// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package npipe

import (
	"strings"
	"testing"
)

// TestPath checks that only local, single-component pipe URLs can name a pipe.
func TestPath(t *testing.T) {
	long := strings.Repeat("a", 200)
	for _, tc := range []struct{ endpoint, path string }{
		{"npipe:///aZ-09_", `\\.\pipe\aZ-09_`},
		{"npipe:///" + long, `\\.\pipe\` + long},
		{"npipe:///" + long + "a", ""},
		{"npipe:///", ""},
		{"npipe:/name", ""},
		{"npipe://name", ""},
		{"npipe:////name", ""},
		{"npipe://remote/name", ""},
		{"npipe://user@/name", ""},
		{"NPIPE:///name", ""},
		{"npipe:///a/b", ""},
		{`npipe:///a\b`, ""},
		{`npipe:///..\b`, ""},
		{"npipe:///a%62", ""},
		{"npipe:///a?b", ""},
		{"npipe:///a#b", ""},
		{"npipe:///a.b", ""},
		{"npipe:///a b", ""},
		{"npipe:///é", ""},
		{"unix:///name", ""},
	} {
		if path, ok := Path(tc.endpoint); path != tc.path || ok != (tc.path != "") {
			t.Errorf("Path(%q) = %q, %t; want %q", tc.endpoint, path, ok, tc.path)
		}
	}
}
