// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/ui"
)

// runUIForSite runs `varve ui` with args and reports the site the runner
// was given, or that no runner started.
func runUIForSite(t *testing.T, args ...string) (site *ui.Site, started bool, stderr string, exit int) {
	t.Helper()

	var errorOutput bytes.Buffer
	root := New(nil, nil, io.Discard, &errorOutput, BuildInfo{}, Runners{
		UI: func(_ context.Context, _ io.Writer, options ui.Options, _ bool) error {
			site, started = options.Site, true
			return nil
		},
	})
	exit = Run(t.Context(), root, append([]string{"ui", "--no-open"}, args...))

	return site, started, errorOutput.String(), exit
}

func writeSiteFile(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "site.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// TestSiteFileReachesTheRunner reads the file --site names, or the one
// VARVE_SITE names when the flag is not given, and starts without either.
func TestSiteFileReachesTheRunner(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_SITE", "")
	fromFlag := writeSiteFile(t, `{"notice":{"text":"from the flag"}}`)
	fromEnvironment := writeSiteFile(t, `{"notice":{"text":"from the environment"}}`)

	if site, started, stderr, exit := runUIForSite(t); exit != exitDone || !started || site != nil {
		t.Fatalf("without a site file: exit %d, started %v, site %+v, stderr %q", exit, started, site, stderr)
	}
	if site, _, stderr, exit := runUIForSite(t, "--site", fromFlag); exit != exitDone || site == nil || site.Notice.Text != "from the flag" {
		t.Fatalf("--site: exit %d, site %+v, stderr %q", exit, site, stderr)
	}

	t.Setenv("VARVE_SITE", fromEnvironment)
	if site, _, stderr, exit := runUIForSite(t); exit != exitDone || site == nil || site.Notice.Text != "from the environment" {
		t.Fatalf("VARVE_SITE: exit %d, site %+v, stderr %q", exit, site, stderr)
	}
	if site, _, stderr, exit := runUIForSite(t, "--site", fromFlag); exit != exitDone || site == nil || site.Notice.Text != "from the flag" {
		t.Fatalf("--site with VARVE_SITE: exit %d, site %+v, stderr %q", exit, site, stderr)
	}
}

// TestSiteFileMistakesAreUsageErrors refuses --site without its file, and
// a site file whose page is null, misspelled in case, repeated or holds a
// control character: exit 2, a message that names the file and the
// member, and no server.
func TestSiteFileMistakesAreUsageErrors(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_SITE", "")

	for _, test := range []struct{ file, want string }{
		{"", "error: --site needs FILE\n"},
		{`{"page":null}`, "page must not be null"},
		{`{"page":{"title":null,"description":"Archive"}}`, "page.title must not be null"},
		{`{"Page":{"title":"First","Title":"Last"}}`, `unknown member "Page"`},
		{`{"page":{"title":"X"},"page":{"description":"A"}}`, "page is given twice"},
		{`{"page":{"title":"\u0000"}}`, "page.title must be one line without control characters"},
	} {
		args := []string{"--site"}
		want := test.want
		if test.file != "" {
			path := writeSiteFile(t, test.file)
			args = append(args, path)
			want = "error: site file " + path + ": " + test.want + "\n"
		}
		_, started, stderr, exit := runUIForSite(t, args...)
		want += "  see: varve ui --help\n"
		if exit != exitUsage || started || stderr != want {
			t.Errorf("%s: exit %d, started %v, stderr %q, want %q", test.file, exit, started, stderr, want)
		}
	}
}
