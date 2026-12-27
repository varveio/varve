// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestUnicodePrefixSuccessor(t *testing.T) {
	maxRune := string(utf8.MaxRune)

	tests := []struct {
		name   string
		prefix string
		want   string
		wantOK bool
	}{
		{name: "empty", prefix: "", want: "", wantOK: false},
		{name: "ascii", prefix: "geo", want: "gep", wantOK: true},
		{name: "single ascii", prefix: "a", want: "b", wantOK: true},
		{name: "ascii boundary 0x7f", prefix: "\x7f", want: "\u0080", wantOK: true},
		{name: "multibyte", prefix: "café", want: "cafê", wantOK: true},
		{name: "skip surrogate range", prefix: "a\uD7FF", want: "a\uE000", wantOK: true},
		{name: "bare U+D7FF", prefix: "\uD7FF", want: "\uE000", wantOK: true},
		{name: "U+E000 normal increment", prefix: "\uE000", want: "\uE001", wantOK: true},
		{name: "drop one trailing U+10FFFF", prefix: "a" + maxRune, want: "b", wantOK: true},
		{name: "drop multiple trailing U+10FFFF", prefix: "ab" + maxRune + maxRune, want: "ac", wantOK: true},
		{name: "drop trailing U+10FFFF before U+D7FF", prefix: "\uD7FF" + maxRune, want: "\uE000", wantOK: true},
		{name: "single U+10FFFF", prefix: maxRune, want: "", wantOK: false},
		{name: "all U+10FFFF", prefix: maxRune + maxRune + maxRune, want: "", wantOK: false},
		{name: "invalid utf8", prefix: "a\xff", want: "", wantOK: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := UnicodePrefixSuccessor(tc.prefix)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("UnicodePrefixSuccessor(%q) = (%q, %t), want (%q, %t)", tc.prefix, got, ok, tc.want, tc.wantOK)
			}
			if !ok {
				return
			}
			if !utf8.ValidString(got) {
				t.Errorf("successor %q is not valid UTF-8", got)
			}
			if !(tc.prefix < got) {
				t.Errorf("expected prefix %q < successor %q", tc.prefix, got)
			}
			// Sample strings that share prefix must fall strictly inside [prefix, got).
			for _, suffix := range []string{"", "\x00", "a", "\uD7FF", "\uE000", maxRune} {
				sample := tc.prefix + suffix
				if !(sample >= tc.prefix && sample < got) {
					t.Errorf("sample %q not in [%q, %q)", sample, tc.prefix, got)
				}
			}
			if strings.HasPrefix(got, tc.prefix) {
				t.Errorf("successor %q must not have prefix %q", got, tc.prefix)
			}
		})
	}
}
