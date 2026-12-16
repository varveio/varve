// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/ui"
)

func TestServerFlagsReachRunners(t *testing.T) {
	hosts := []string{"first.example", "second.example:8080"}
	for _, name := range []string{"serve", "ui"} {
		t.Run(name, func(t *testing.T) {
			var got []string
			var readOnly bool
			root := New(nil, nil, io.Discard, io.Discard, BuildInfo{}, Runners{
				Serve: func(_ context.Context, options ServeOptions) error {
					got, readOnly = options.Authorities, options.ReadOnly
					return nil
				},
				UI: func(_ context.Context, _ io.Writer, options ui.Options, _ bool) error {
					got, readOnly = options.AllowedHosts, options.ReadOnly
					if !options.NoAuth {
						t.Error("UI authentication is still enabled")
					}
					return nil
				},
			})
			args := []string{name, "--allowed-host", hosts[0], "--allowed-host", hosts[1], "--read-only"}
			if name == "ui" {
				args = append(args, "--insecure-no-auth")
			}
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, hosts) {
				t.Errorf("allowed hosts = %v, want %v", got, hosts)
			}
			if !readOnly {
				t.Error("--read-only did not reach the runner")
			}
		})
	}
}

// TestReadOnlyUIServesTheLocalRecord refuses --read-only with a server
// endpoint, whose record the browser would edit through it, before any
// server is reached.
func TestReadOnlyUIServesTheLocalRecord(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	stdout, stderr, exit := runCommand(t, []string{"ui", "--read-only", "--no-open", "--endpoint", "http://127.0.0.1:9", "--listen", "127.0.0.1:0"})
	if exit != exitUsage || stdout != "" || !strings.Contains(stderr, "--read-only serves the local record") {
		t.Fatalf("exit %d, stdout %q, stderr %q", exit, stdout, stderr)
	}
}

// TestReadOnlyFlagIsInTheHelp lists --read-only in the help of ui and serve.
func TestReadOnlyFlagIsInTheHelp(t *testing.T) {
	for _, name := range []string{"ui", "serve"} {
		stdout, stderr, exit := runCommand(t, []string{name, "--read-only", "--help"})
		if exit != 0 || !strings.Contains(stdout, "--read-only") {
			t.Errorf("%s --read-only --help: exit %d, stdout %q, stderr %q", name, exit, stdout, stderr)
		}
	}
}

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

// TestSiteFlagNamesItsValue refuses --site without the file it takes.
func TestSiteFlagNamesItsValue(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_SITE", "")

	if _, started, stderr, exit := runUIForSite(t, "--site"); exit != exitUsage || started || !strings.Contains(stderr, "error: --site needs FILE\n") {
		t.Errorf("exit %d, started %v, stderr %q", exit, started, stderr)
	}
}

// TestSiteFileMistakesAreUsageErrors refuses a site file whose page is
// null, misspelled in case, repeated or holds a control character: exit 2, a message
// that names the file and the member, and no server.
func TestSiteFileMistakesAreUsageErrors(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_SITE", "")

	for _, test := range []struct{ file, want string }{
		{`{"page":null}`, "page must not be null"},
		{`{"page":{"title":null,"description":"Archive"}}`, "page.title must not be null"},
		{`{"Page":{"title":"First","Title":"Last"}}`, `unknown member "Page"`},
		{`{"page":{"title":"X"},"page":{"description":"A"}}`, "page is given twice"},
		{`{"page":{"title":"\u0000"}}`, "page.title must be one line without control characters"},
	} {
		path := writeSiteFile(t, test.file)
		_, started, stderr, exit := runUIForSite(t, "--site", path)
		if want := "error: site file " + path + ": " + test.want + "\n"; exit != exitUsage || started || !strings.HasPrefix(stderr, want) {
			t.Errorf("%s: exit %d, started %v, stderr %q, want it to begin %q", test.file, exit, started, stderr, want)
		}
	}
}
