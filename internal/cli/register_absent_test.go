// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
)

// TestRegisteringAnAbsentLocalPathSaysSo checks the note under the
// receipt of register, tag and edit when they register a path typed as a
// path on this machine where nothing is (cli.yaml, register's `prints`):
// the path is registered, the exit code is 0, and the note names no path.
// A path placed by VARVE_PATH_MAP is typed as a path on this machine too,
// without a server and through one. A path that is there, one registered
// already, and one typed by its slug get no note.
func TestRegisteringAnAbsentLocalPathSaysSo(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: filepath.ToSlash(relative), Mount: "test"}, err
	}))

	// A session keeps the flags of its last command, so each command has
	// a session of its own.
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	if _, stderr, status := noteSession(t, home)("storage", "add", root, "--slug", "work", "--no-refresh"); status != 0 {
		t.Fatalf("storage add: exit %d, stderr %q", status, stderr)
	}

	const note = "note: nothing is at that path now\n"
	cases := []struct {
		name   string
		args   []string
		first  string
		stderr string
	}{
		{"tag on a typo", []string{"tag", "typo", "owner=dana", "--no-refresh"}, "Registered work:typo\n", note},
		{"tag again on the path registered", []string{"tag", "typo", "owner=lee", "--no-refresh"}, "Updated work:typo\n", ""},
		{"register an absent path, read", []string{"register", "gone"}, "Registered work:gone (absent)\n", note},
		{"edit an absent path", []string{"edit", "./lost", "-d", "kept", "--no-refresh"}, "Registered work:lost\n", note},
		{"register a folder that is there", []string{"register", "runs", "--no-refresh"}, "Registered work:runs\n", ""},
		{"register an absent path by its slug", []string{"register", "work:later", "--no-refresh"}, "Registered work:later\n", ""},
	}
	for _, c := range cases {
		stdout, stderr, status := noteSession(t, home)(c.args...)
		if status != 0 || !strings.HasPrefix(stdout, c.first) || stderr != c.stderr {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want exit 0, stdout beginning %q and stderr %q", c.name, status, stdout, stderr, c.first, c.stderr)
		}
	}

	t.Setenv("VARVE_PATH_MAP", root+"=work:")
	mapped := func(through string) {
		for _, c := range []struct {
			args  []string
			first string
		}{
			{[]string{"register", "ghost" + through, "--no-refresh"}, "Registered work:ghost" + through + "\n"},
			{[]string{"tag", "./shade" + through, "owner=dana", "--no-refresh"}, "Registered work:shade" + through + "\n"},
		} {
			stdout, stderr, status := noteSession(t, home)(c.args...)
			if status != 0 || !strings.HasPrefix(stdout, c.first) || stderr != note {
				t.Errorf("%v placed by VARVE_PATH_MAP: exit %d, stdout %q, stderr %q, want exit 0, stdout beginning %q and stderr %q", c.args, status, stdout, stderr, c.first, note)
			}
		}
	}
	mapped("")

	backend, closeRecord, err := service.OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)
	t.Setenv("VARVE_ENDPOINT", listener.URL)
	mapped("-served")
}
