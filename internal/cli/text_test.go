// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

func TestPrintable(t *testing.T) {
	for text, want := range map[string]string{
		"two\nlines\tand\r":  `two\u{A}lines\u{9}and\u{D}`,
		`C:\runs`:            `C:\runs`,
		"bell\a\x1b[31m":     `bell\u{7}\u{1B}[31m`,
		"c1\u0085 sep\u2028": `c1\u{85} sep\u{2028}`,
	} {
		if got := printable(text); got != want {
			t.Errorf("printable(%q) = %s, want %s", text, got, want)
		}
	}
}

func TestWriteFieldsEscapesEachLine(t *testing.T) {
	var written strings.Builder
	if err := writeFields(&written, []field{{"Label", "red\x1b[31m\nbell\a"}}); err != nil {
		t.Fatal(err)
	}

	want := "Label:  red\\u{1B}[31m\n        bell\\u{7}\n"
	if got := written.String(); got != want {
		t.Errorf("writeFields = %q, want %q", got, want)
	}
}

func TestFormatBytes(t *testing.T) {
	for _, tc := range []struct {
		size int64
		want string
	}{
		{55845312266240, "50.8 TiB"},
		{(1 << 20) - 51, "1.0 MiB"},
		{1152, "1.1 KiB"},
	} {
		if got := formatBytes(tc.size); got != tc.want {
			t.Errorf("formatBytes(%d) = %q, want %q", tc.size, got, tc.want)
		}
	}
}
