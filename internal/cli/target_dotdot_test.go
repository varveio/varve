// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
)

func TestWriteDotDotAfterLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("local Filesystem fixture requires a POSIX mount")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("NO_COLOR", "1")

	for _, dir := range []string{"actual/deep", "actual/pick", "pick", "sub", "lab:old"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, link := range [][2]string{{"actual/deep", "hop"}, {"actual", "outer"}, {"deep", "actual/inner"}, {"../hop", "lab:old/hop"}} {
		if err := os.Symlink(link[0], link[1]); err != nil {
			t.Fatal(err)
		}
	}

	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: filepath.ToSlash(relative), Mount: "test"}, err
	}))
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := func(args ...string) (string, string, int) {
		return noteSession(t, home)(args...)
	}
	if _, stderr, exit := run("storage", "add", ".", "--slug", "work", "--no-refresh"); exit != 0 {
		t.Fatalf("storage add exited %d: %s", exit, stderr)
	}

	const word = "hop/../pick"
	absolute := root + "/" + word
	for _, tc := range []struct {
		name, word, link, clean string
		args                    []string
	}{
		{"register", word, "hop", "pick", []string{"register", word, "--no-refresh"}},
		{"absolute", absolute, "hop", "pick", []string{"register", absolute, "--no-refresh"}},
		{"first link", "outer/inner/../pick", "outer", "outer/pick", []string{"register", "outer/inner/../pick", "--no-refresh"}},
		{"edit", word, "hop", "pick", []string{"edit", word, "-d", "example", "--no-refresh"}},
		{"tag", word, "hop", "pick", []string{"tag", word, "owner=dana", "--no-refresh"}},
		{"untag", word, "hop", "pick", []string{"untag", word, "owner"}},
		{"unregister", word, "hop", "pick", []string{"unregister", word}},
		{"refresh", word, "hop", "pick", []string{"refresh", word}},
		{"relink source", word, "hop", "pick", []string{"relink", word, "work:sub"}},
		{"relink destination", word, "hop", "pick", []string{"relink", "work:sub", word}},
		{"storage add", word, "hop", "pick", []string{"storage", "add", word, "--no-refresh"}},
		{"storage edit", "lab:old/hop/../pick", "lab:old/hop", "lab:old/pick", []string{"storage", "edit", "work", "--path", "lab:old/hop/../pick"}},
		{"inventory import", word, "hop", "pick", []string{"inventory", "import", "work", word}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, exit := run(tc.args...)
			want := fmt.Sprintf("error: %s has a .. after the symbolic link %s; without following the link it is %s\n  to name the folder you mean: type its path without ..\n", tc.word, filepath.Join(root, tc.link), filepath.Join(root, tc.clean))
			if exit != 1 || stdout != "" || stderr != want {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit 1, empty stdout, and %q", exit, stdout, stderr, want)
			}
		})
	}

	t.Run("JSON refusal and no registration", func(t *testing.T) {
		stdout, stderr, exit := run("register", word, "--no-refresh", "-o", "json")
		if exit != 1 || stdout != "" || !strings.Contains(stderr, `"code": "INVALID_PATH"`) ||
			!strings.Contains(stderr, `"path": "hop/../pick"`) || !strings.Contains(stderr, `"reason": "dotdot_across_link"`) {
			t.Errorf("JSON refusal: exit %d, stdout %q, stderr %q", exit, stdout, stderr)
		}
		_, stderr, exit = run("show", "work:pick", "-o", "json")
		if exit != 1 || !strings.Contains(stderr, `"code": "PATH_NOT_REGISTERED"`) {
			t.Errorf("pick should remain unregistered: exit %d, stderr %q", exit, stderr)
		}
	})

	t.Run("show uses the text path", func(t *testing.T) {
		if _, stderr, exit := run("register", "work:pick", "--no-refresh"); exit != 0 {
			t.Fatalf("register pick: exit %d, stderr %q", exit, stderr)
		}
		want, stderr, exit := run("show", "work:pick", "-o", "json")
		if exit != 0 || stderr != "" {
			t.Fatalf("show work:pick: exit %d, stderr %q", exit, stderr)
		}
		stdout, stderr, exit := run("show", word, "-o", "json")
		if exit != 0 || stderr != "" || stdout != want {
			t.Errorf("show: exit %d, stdout %q, stderr %q; want %q", exit, stdout, stderr, want)
		}
	})

	t.Run("other spellings keep their behavior", func(t *testing.T) {
		for _, word := range []string{"sub/../hop/pick", "hop/pick"} {
			_, stderr, exit := run("register", word, "--no-refresh")
			if exit != 1 || !strings.Contains(stderr, "symbolic link") || strings.Contains(stderr, "has a .. after") {
				t.Errorf("%s: exit %d, stderr %q; want the registration operation's link refusal", word, exit, stderr)
			}
		}
		for _, word := range []string{"gone/../pick", "file://" + root + "/hop/../pick"} {
			if _, stderr, exit := run("register", word, "--no-refresh"); exit != 0 {
				t.Errorf("%s: exit %d, stderr %q; want success", word, exit, stderr)
			}
		}
		if _, stderr, exit := run("register", "work:hop/../pick", "--no-refresh"); exit != 1 ||
			!strings.Contains(stderr, "is not a valid path for this storage") {
			t.Errorf("storage-qualified target: exit %d, stderr %q; want the operation's path refusal", exit, stderr)
		}
		t.Chdir("hop")
		if _, stderr, exit := run("register", "../pick", "--no-refresh"); exit != 0 {
			t.Errorf("from linked cwd: exit %d, stderr %q; want success", exit, stderr)
		}
	})
}
