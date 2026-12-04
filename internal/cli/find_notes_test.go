// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/testtemp"
)

// findNotesRecord is a record of a Filesystem lab whose root and paths a
// and b are registered and never refreshed, a with the tag set=a and b
// with set=b: the key set has three values, the root's being none. Its run
// returns standard output and standard error of a command that exits 0.
func findNotesRecord(t *testing.T) (root string, run func(args ...string) (string, string)) {
	t.Helper()
	root = testtemp.ResolvedDir(t)
	for _, name := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	_, connect := openLocalTestClient(t)

	run = func(args ...string) (string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		if exit := cli.Run(t.Context(), command, args); exit != 0 {
			t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, exit, &stdout, &stderr)
		}
		return stdout.String(), stderr.String()
	}

	run("storage", "add", root, "--slug", "lab", "--no-refresh")
	run("register", filepath.Join(root, "a"), "--no-refresh", "--tag", "set=a")
	run("register", filepath.Join(root, "b"), "--no-refresh", "--tag", "set=b")

	return root, run
}

func TestFindGroupCutNote(t *testing.T) {
	root, run := findNotesRecord(t)
	const cut = "note: 1 of 3 values of set shown; --group-limit 3 for every value\n"

	for _, format := range []string{"table", "wide", "tsv"} {
		_, stderr := run("find", root, "--group-by", "set", "--group-limit", "1", "-o", format)
		if !strings.Contains(stderr, cut) {
			t.Errorf("-o %s: want %q in standard error, got %q", format, cut, stderr)
		}
	}

	_, stderr := run("find", root, "--group-by", "set")
	if strings.Contains(stderr, "values of set shown") {
		t.Errorf("every value printed: want no note of a cut, got %q", stderr)
	}
}

func TestFindGroupUnrefreshedNote(t *testing.T) {
	root, run := findNotesRecord(t)

	for _, format := range []string{"table", "wide"} {
		_, stderr := run("find", root, "--group-by", "set", "-o", format)
		want := "note: set: 3 paths were never refreshed and are not in FILES or SIZE\n"
		if !strings.Contains(stderr, want) {
			t.Errorf("-o %s: want %q in standard error, got %q", format, want, stderr)
		}
	}

	_, stderr := run("find", root, "--group-by", "set", "--group-limit", "1")
	want := "note: set: 1 path was never refreshed and is not in FILES or SIZE\n"
	if !strings.Contains(stderr, want) {
		t.Errorf("one value printed: want %q in standard error, got %q", want, stderr)
	}

	_, stderr = run("find", root, "--group-by", "set", "-o", "tsv")
	if strings.Contains(stderr, "never refreshed") {
		t.Errorf("-o tsv: want no note of a path never refreshed, got %q", stderr)
	}
}

func TestFindNoRowNote(t *testing.T) {
	root, run := findNotesRecord(t)
	const none = "note: no registered paths match\n"

	for _, args := range [][]string{
		{"find", root, "--tag", "set=none"},
		{"find", root, "--tag", "set=none", "-o", "wide"},
		{"find", root, "--tag", "set=none", "--group-by", "set"},
		{"search", "no-such-word-anywhere"},
	} {
		stdout, stderr := run(args...)
		if stdout != "" || stderr != none {
			t.Errorf("%v: want no output and %q, got %q and %q", args, none, stdout, stderr)
		}
	}

	stdout, stderr := run("find", root, "--tag", "set=none", "-o", "tsv")
	if stderr != "" || !strings.HasPrefix(stdout, "storage_id\tpath\tkind\t") || strings.Count(stdout, "\n") != 1 {
		t.Errorf("-o tsv: want the header row alone and no note, got %q and %q", stdout, stderr)
	}

	stdout, stderr = run("find", root, "--tag", "set=none", "-o", "json")
	if stderr != "" || !strings.Contains(stdout, `"items": []`) {
		t.Errorf("-o json: want the answer with no item and no note, got %q and %q", stdout, stderr)
	}
}
