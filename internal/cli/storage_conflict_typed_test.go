// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/service"
)

// TestStorageAddPathStyleConflictNamesTheFlagTyped repeats storage add
// on a real record with the other path style: the refusal and its step
// name the flag that was typed, --no-s3-path-style or --s3-path-style
// (cli.yaml, *Errors*, STORAGE_CONFLICT), and leaving the flag out is no
// conflict.
func TestStorageAddPathStyleConflictNamesTheFlagTyped(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("NO_COLOR", "1")

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	add := func(slug string, flags ...string) (string, string, int) {
		args := append([]string{"storage", "add", "s3://example-" + slug, "--s3-region", "eu-west-1"}, flags...)

		return noteSession(t, home)(args...)
	}
	for _, first := range [][]string{{"styled", "--s3-path-style"}, {"hosted", "--no-s3-path-style"}} {
		if _, stderr, status := add(first[0], first[1], "--slug", first[0]); status != 0 {
			t.Fatalf("storage add %s: exit %d, stderr %q", first[0], status, stderr)
		}
	}

	cases := []struct {
		slug string
		flag string
	}{
		{"styled", "--no-s3-path-style"},
		{"hosted", "--s3-path-style"},
	}
	for _, c := range cases {
		want := "error: " + c.slug + " is recorded already, and its " + c.flag + " is not the one given\n" +
			"  path style is fixed when a Bucket is added: leave out " + c.flag + " to keep " + c.slug + " as it is\n"
		if stdout, stderr, status := add(c.slug, c.flag); status != 1 || stdout != "" || stderr != want {
			t.Errorf("%s again with %s: exit %d, stdout %q, stderr %q, want exit 1 and stderr %q", c.slug, c.flag, status, stdout, stderr, want)
		}

		already := "Bucket " + c.slug + " is already added\n"
		if stdout, stderr, status := add(c.slug); status != 0 || !strings.HasPrefix(stdout, already) || stderr != "" {
			t.Errorf("%s again without the flag: exit %d, stdout %q, stderr %q, want exit 0 and stdout beginning %q", c.slug, status, stdout, stderr, already)
		}
	}
}
