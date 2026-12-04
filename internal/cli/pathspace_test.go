// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os/exec"
	"runtime"
	"testing"
)

// TestFormToTypeOfAnEndSpace checks the form to type of a TARGET in which a
// space begins or ends a component (api/v1/spec/cli/output-names.md#the-form-to-type, *The form to
// type*): single quotes with the space as it is, or $'…' with the space as
// it is when another character is replaced; a space inside a component
// gives no form.
func TestFormToTypeOfAnEndSpace(t *testing.T) {
	cases := []struct {
		name   string
		target string
		want   string
	}{
		{"space ending a key", "archive:runs/x ", "'archive:runs/x '"},
		{"space beginning a key", "archive: x", "'archive: x'"},
		{"space beginning a later component", "archive:runs/ x", "'archive:runs/ x'"},
		{"two spaces and a quote", "archive:it's  ", `'archive:it'\''s  '`},
		{"space inside a component", "archive:my runs/x", ""},
		{"space beside another replacement", "archive:x\x1b ", `$'archive:x\033 '`},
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
			if got == "" || bash == "" {
				return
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
