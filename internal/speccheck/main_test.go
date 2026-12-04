// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestRead(t *testing.T) {
	c := inventory{counts{}, counts{}}
	c.read("Only `A_B` and `A_B`, exits 12; exit 12. INTERNAL. ‘Check this.’ \"Try\nagain.\" 'It isn't here.'\n" +
		"``a ` b`` or `two\nlines`; \\`literal. At\nleast one. [None](x#only-after).\n" +
		"```text\n`sample`\n```\n")
	want := counts{"code A_B": 2, "error A_B": 2, "error INTERNAL": 1, "exit 12": 2,
		"quote ‘Check this.’": 1, "quote \"Try\nagain.\"": 1, "quote 'It isn't here.'": 1,
		"code a ` b": 1, "code two\nlines": 1}
	if !maps.Equal(c.literals, want) {
		t.Errorf("literals = %#v, want %#v", c.literals, want)
	}
	if !maps.Equal(c.scope, counts{"only": 1, "at least": 1, "none": 1}) {
		t.Errorf("scope = %#v", c.scope)
	}
}

// A ref supplies both originals even after the working files have changed.
// Scope differences are advisory; a surplus literal fails even if it was
// already present, and every changed count appears in the same report.
func TestCompareSplit(t *testing.T) {
	t.Chdir(t.TempDir())
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s: %v", args, out, err)
		}
	}
	git("init", "-q")
	write("one", "Each `key` says “Try again.” and exits 2.")
	write("two", "`key` gives BAD_KEY.")
	git("add", "--", "one", "two")
	git("-c", "user.email=test@example.invalid", "-c", "user.name=Test", "commit", "-qm", "source", "--", "one", "two")
	write("one", "BAD_KEY. Every `key` gives exit 2.")
	write("two", "“Try again.” `key`")
	args := []string{"HEAD", "one", "two", "--", "two", "one"}
	var out bytes.Buffer
	if err := run(args, &out); err != nil || !strings.Contains(out.String(), "2 scope-word differences") {
		t.Fatalf("scope-only change: %v\n%s", err, &out)
	}
	write("two", "`key` `key`")
	out.Reset()
	if err := run(args, &out); err == nil {
		t.Fatal("accepted changed literals")
	}
	for _, want := range []string{`2 -> 3  "code key"`, `1 -> 0  "quote “Try again.”"`, "2 literal differences", "2 scope-word differences"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %s in report:\n%s", want, &out)
		}
	}
}
