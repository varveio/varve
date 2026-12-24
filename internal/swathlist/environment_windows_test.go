// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// TestEnvironmentBlockKeepsTheLastOfAName gives a block two spellings of
// one name and two per-drive directories, whose names begin with "=", then
// a bare entry and an empty one beside a variable of the bare one's name.
func TestEnvironmentBlockKeepsTheLastOfAName(t *testing.T) {
	for _, test := range []struct {
		environment []string
		want        []string
	}{
		{
			environment: []string{"no_proxy=first", "=D:=D:\\work", "PATH=C:\\bin", "NO_PROXY=last", "=C:=C:\\home"},
			want:        []string{"=C:=C:\\home", "=D:=D:\\work", "NO_PROXY=last", "PATH=C:\\bin"},
		},
		{
			environment: []string{"PATH=C:\\bin", "PATH", ""},
			want:        []string{"PATH=C:\\bin", "PATH"},
		},
	} {
		block, err := environmentBlock(test.environment)
		if err != nil {
			t.Fatal(err)
		}
		entries := strings.Split(string(utf16.Decode(block[:len(block)-2])), "\x00")
		if !slices.Equal(entries, test.want) {
			t.Fatalf("the block of %q holds %q, want %q", test.environment, entries, test.want)
		}
	}
}
