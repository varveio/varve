// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"runtime/debug"
	"strings"
	"testing"
)

func TestVersionFromBuildInfo(t *testing.T) {
	original := readBuildInfo
	t.Cleanup(func() { readBuildInfo = original })
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: "v0.1.0"}}, true
	}

	for _, arg := range []string{"version", "--version"} {
		t.Run(arg, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			build := BuildInfo{Version: developmentVersion}
			root := New(nil, nil, &stdout, &stderr, build, Runners{})
			if status := Run(t.Context(), root, []string{arg}); status != 0 {
				t.Fatalf("exit status = %d, stderr = %q", status, stderr.String())
			}
			line, _, _ := strings.Cut(stdout.String(), "\n")
			if line != "varve v0.1.0" {
				t.Errorf("first line = %q, want %q", line, "varve v0.1.0")
			}
		})
	}
}

// --version prints the version line and then the website, as the last line
// of varve version does, and nothing else.
func TestVersionFlagPrintsWebsite(t *testing.T) {
	original := readBuildInfo
	t.Cleanup(func() { readBuildInfo = original })
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: "v0.1.0"}}, true
	}

	var stdout, stderr bytes.Buffer
	root := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
	exit := Run(t.Context(), root, []string{"--version"})
	got := commandRun{stdout: stdout.String(), stderr: stderr.String(), exit: exit}
	got.check(t, commandRun{stdout: "varve v0.1.0\nhttps://varve.io\n"})
}

// A development build stamped with its commit, as the release target makes
// in an untagged checkout, keeps its stamped version over Go's.
func TestStampedVersionWins(t *testing.T) {
	original := readBuildInfo
	t.Cleanup(func() { readBuildInfo = original })
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261129002544-2f36aba415cc+dirty"}}, true
	}

	var stdout, stderr bytes.Buffer
	build := BuildInfo{Version: developmentVersion, Commit: "2f36aba"}
	root := New(nil, nil, &stdout, &stderr, build, Runners{})
	if status := Run(t.Context(), root, []string{"version", "-o", "json"}); status != 0 {
		t.Fatalf("exit status = %d, stderr = %q", status, stderr.String())
	}

	var got versionJSON
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("decode %q: %v", stdout.String(), err)
	}
	if got.Version != developmentVersion {
		t.Errorf("version = %q, want %q", got.Version, developmentVersion)
	}
}

func TestVersionTSVExactRowsAndNoHeader(t *testing.T) {
	build := BuildInfo{Version: "v0.1.0", Commit: "2f36aba", Date: "2026-11-30T03:59:09Z"}
	const header = "version\tcommit\tbuilt_at\n"
	const row = "v0.1.0\t2f36aba\t2026-11-30T03:59:09.000000000Z\n"

	for _, tc := range []struct {
		name  string
		flags []string
		want  string
	}{
		{"header", nil, header + row},
		{"no-header", []string{"--no-header"}, row},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			root := New(nil, nil, &stdout, &stderr, build, Runners{})
			args := append([]string{"version", "-o", "tsv"}, tc.flags...)
			exit := Run(t.Context(), root, args)
			got := commandRun{stdout: stdout.String(), stderr: stderr.String(), exit: exit}
			got.check(t, commandRun{stdout: tc.want})
		})
	}
}
