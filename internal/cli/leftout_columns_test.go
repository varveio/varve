// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/testtemp"
)

// TestOmissionCounterFields checks that explicit field selection prints
// omission counters in the projected CLI output.
func TestOmissionCounterFields(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Filesystem on Windows waits for its lister")
	}
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	work := testtemp.ResolvedDir(t)
	if err := os.Mkdir(filepath.Join(work, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, connect := openLocalTestClient(t)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		if exit := cli.Run(t.Context(), command, args); exit != 0 {
			t.Fatalf("%v: exit %d, stderr %q", args, exit, stderr.String())
		}
		return stdout.String()
	}

	run(t, "storage", "add", work, "--slug", "work", "--no-refresh")
	run(t, "register", "work:child", "--no-refresh")

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"paths_tsv", []string{"paths", "work:", "--fields", "unmeasured_entries", "-o", "tsv"}, "unmeasured_entries\n\\N\n\\N\n"},
		{"nearest_table", []string{"paths", "work:", "--nearest", "--fields", "unsized_files"}, "UNSIZED\n—\n"},
		{"nearest_wide", []string{"paths", "work:", "--nearest", "--fields", "unmeasured_entries", "-o", "wide"}, "UNMEASURED\n—\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := run(t, tc.args...)
			if got != tc.want {
				t.Errorf("%v: stdout %q, want %q", tc.args, got, tc.want)
			}
		})
	}

	t.Run("ls_tsv", func(t *testing.T) {
		run(t, "inventory", "create", "work")
		const want = "unsized_files\n\\N\n"
		if got := run(t, "ls", "work:", "--fields", "unsized_files", "-o", "tsv"); got != want {
			t.Errorf("ls stdout %q, want %q", got, want)
		}
	})
}
