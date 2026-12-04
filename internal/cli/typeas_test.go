// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// TestFormToType checks the rule of the form to type
// (api/v1/spec/cli/output-names.md#the-form-to-type, *The form to type*): each row's form is the
// expected word, holds no character that printable replaces, and is read
// back by a POSIX shell as the TARGET.
func TestFormToType(t *testing.T) {
	cases := []struct {
		name   string
		target string
		want   string
	}{
		{"plain key", "archive:good/x", ""},
		{"plain key with a quote and a backslash", `archive:it's\here`, ""},
		{"escape and line feed", "archive:evil\x1b[31m\nred", `$'archive:evil\033[31m\nred'`},
		{"tab and carriage return", "archive:a\tb\rc", `$'archive:a\tb\rc'`},
		{"other C0 and DEL", "archive:\x01\x1f\x7f", `$'archive:\001\037\177'`},
		{"C1 control", "archive:a\u0085b", `$'archive:a\302\205b'`},
		{"zero width space", "archive:zero\u200bwidth", `$'archive:zero\342\200\213width'`},
		{"bidirectional override", "archive:\u202etxt", `$'archive:\342\200\256txt'`},
		{"byte order mark", "archive:\ufeff", `$'archive:\357\273\277'`},
		{"soft hyphen", "archive:a\u00adb", `$'archive:a\302\255b'`},
		{"tag character", "archive:\U000E0041", `$'archive:\363\240\201\201'`},
		{"line and paragraph separators", "archive:\u2028\u2029", `$'archive:\342\200\250\342\200\251'`},
		{"quote and backslash beside a replacement", "archive:it's\\\x1b", `$'archive:it\'s\\\033'`},
		{"other characters as they are", "archive:é$`\"!*\x1b", "$'archive:é$`\"!*\\033'"},
		{"the characters \\u{ themselves", `archive:lit\u{A}x`, `'archive:lit\u{A}x'`},
		{"the characters \\u{ and a quote", `archive:it's\u{A}`, `'archive:it'\''s\u{A}'`},
		{"U+0000 has no form", "archive:a\x00\x1b", ""},
	}

	bash, err := exec.LookPath("bash")
	if err != nil || runtime.GOOS == "windows" {
		bash = ""
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := formToType(c.target)
			if got != c.want {
				t.Fatalf("formToType(%q) = %q, want %q", c.target, got, c.want)
			}
			if got == "" {
				return
			}
			if strings.ContainsFunc(got, hostile) {
				t.Fatalf("form %q holds a character a terminal acts on", got)
			}
			if bash == "" {
				t.Skip("no POSIX shell to read the form back")
			}

			out, err := exec.Command(bash, "-c", "printf %s "+got).Output()
			if err != nil {
				t.Fatalf("bash -c 'printf %%s %s': %v", got, err)
			}
			if string(out) != c.target {
				t.Fatalf("bash reads %q back as %q, want %q", got, out, c.target)
			}
		})
	}
}
