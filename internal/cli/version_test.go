// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"runtime/debug"
	"strings"
	"testing"
)

// TestVersionOutput prints the version of a build as varve version and
// --version do in each format: an unstamped build shows the module version
// Go recorded, and a build the release target stamped, a development
// build of an untagged checkout included, keeps its stamped version.
// --version prints version's first line and then the website, as the
// last line of varve version does, and nothing else.
func TestVersionOutput(t *testing.T) {
	const date = "2026-11-30T03:59:09Z"
	unstamped := BuildInfo{Version: developmentVersion, Date: date}
	stamped := BuildInfo{Version: developmentVersion, Commit: "2f36aba", Date: date}
	released := BuildInfo{Version: "v0.1.0", Commit: "2f36aba", Date: date}

	for _, tc := range []struct {
		name   string
		module string // the version Go recorded
		build  BuildInfo
		args   []string
		want   string
	}{
		{"unstamped", "v0.1.0", unstamped, []string{"version"}, "varve v0.1.0\ncommit: \nbuilt: 2026-11-30T03:59:09.000000000Z\nhttps://varve.io\n"},
		{"unstamped --version", "v0.1.0", unstamped, []string{"--version"}, "varve v0.1.0\nhttps://varve.io\n"},
		{"stamped development build", "v0.0.0-20261129002544-2f36aba415cc+dirty", stamped, []string{"version"}, "varve " + developmentVersion + "\ncommit: 2f36aba\nbuilt: 2026-11-30T03:59:09.000000000Z\nhttps://varve.io\n"},
		{"stamped development build as JSON", "v0.0.0-20261129002544-2f36aba415cc+dirty", stamped, []string{"version", "-o", "json"}, `{"version": "` + developmentVersion + `", "commit": "2f36aba", "built_at": "2026-11-30T03:59:09.000000000Z"}`},
		{"TSV", "v0.0.0-20261129002544-2f36aba415cc+dirty", released, []string{"version", "-o", "tsv"}, "version\tcommit\tbuilt_at\nv0.1.0\t2f36aba\t2026-11-30T03:59:09.000000000Z\n"},
		{"TSV without its header", "v0.0.0-20261129002544-2f36aba415cc+dirty", released, []string{"version", "-o", "tsv", "--no-header"}, "v0.1.0\t2f36aba\t2026-11-30T03:59:09.000000000Z\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := readBuildInfo
			t.Cleanup(func() { readBuildInfo = original })
			readBuildInfo = func() (*debug.BuildInfo, bool) {
				return &debug.BuildInfo{Main: debug.Module{Version: tc.module}}, true
			}

			var stdout, stderr bytes.Buffer
			exit := Run(t.Context(), New(nil, nil, &stdout, &stderr, tc.build, Runners{}), tc.args)
			got := commandRun{stdout.String(), stderr.String(), exit}
			if strings.HasPrefix(tc.want, "{") {
				if exit != 0 || stderr.Len() != 0 || !sameJSON(t, got.stdout, tc.want) {
					t.Errorf("got %+v, want exit 0 and %s", got, tc.want)
				}
				return
			}
			got.check(t, commandRun{stdout: tc.want})
		})
	}
}
