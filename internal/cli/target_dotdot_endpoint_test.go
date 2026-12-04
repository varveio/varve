// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteDotDotAfterLinkThroughEndpoint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses POSIX symlinks")
	}
	caller, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(caller)
	if err := os.Symlink("missing", "hop"); err != nil {
		t.Fatal(err)
	}

	// The mapped TARGET and the server PATH and LOCATION all start from
	// a word typed here. The first link is dangling but still a link.
	t.Setenv("VARVE_PATH_MAP", caller+"=work:")
	slug := "work"
	server, requests := serveRoutes(t, filesystemRoutes(filesystemFixture(t.TempDir(), &slug)))
	for _, args := range [][]string{
		{"register", "hop/../pick", "--no-refresh"},
		{"storage", "add", "hop/../pick", "--no-refresh"},
		{"inventory", "import", "work", "hop/../pick"},
	} {
		got := runAgainst(t, server, append(args, "-o", "json")...)
		if got.exit != 1 || got.stdout != "" || !strings.Contains(got.stderr, "dotdot_across_link") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want local dotdot_across_link", args, got.exit, got.stdout, got.stderr)
		}
	}

	requests.mu.Lock()
	defer requests.mu.Unlock()
	if len(requests.sent) != 0 {
		t.Errorf("requests = %+v; want no requests", requests.sent)
	}
}

func TestWriteDotDotAfterUninspectableThroughEndpoint(t *testing.T) {
	root := dotDotLockedDirectory(t)
	t.Chdir(root)
	t.Setenv("VARVE_PATH_MAP", root+"=work:")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("NO_COLOR", "1")
	slug := "work"
	server, requests := serveRoutes(t, filesystemRoutes(filesystemFixture(t.TempDir(), &slug)))

	const word = "locked/sub/../pick"
	sentence := fmt.Sprintf("%s has a .. after %s, which could not be checked for a link: permission denied; as text it is %s",
		word, filepath.Join(root, "locked", "sub"), filepath.Join(root, "locked", "pick"))
	got := runAgainst(t, server, "register", word, "--no-refresh")
	got.check(t, commandRun{exit: 1, stderr: "error: " + sentence + "\n  to name the folder you mean: type its path without ..\n"})

	got = runAgainst(t, server, "register", word, "--no-refresh", "-o", "json")
	var body struct {
		Error struct {
			Code    string
			Message string
			Details map[string]string
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(got.stderr), &body); err != nil {
		t.Errorf("decode JSON refusal: %v", err)
	}
	if got.exit != 1 || got.stdout != "" || body.Error.Code != "INVALID_PATH" ||
		body.Error.Message != sentence || body.Error.Details["path"] != word || body.Error.Details["reason"] != "dotdot_across_link" {
		t.Errorf("JSON refusal: exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
	}

	requests.mu.Lock()
	defer requests.mu.Unlock()
	if len(requests.sent) != 0 {
		t.Errorf("requests = %+v; want no requests", requests.sent)
	}
}

func TestWriteDotDotAfterAbsentComponent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX path")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	got, err := hostGrammar().nativePath("missing/../pick", true)
	if want := filepath.Join(root, "pick"); err != nil || got != want {
		t.Errorf("path = %q, error = %v; want %q", got, err, want)
	}
}

func TestWriteUninspectableWithoutLaterDotDot(t *testing.T) {
	root := dotDotLockedDirectory(t)
	t.Chdir(root)
	if err := os.Mkdir("before", 0o700); err != nil {
		t.Fatal(err)
	}

	got, err := hostGrammar().nativePath("before/../locked/sub", true)
	if want := filepath.Join(root, "locked", "sub"); err != nil || got != want {
		t.Errorf("path = %q, error = %v; want %q", got, err, want)
	}
}

func dotDotLockedDirectory(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses POSIX directory permissions")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root can bypass chmod 000 directory permissions")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(root, "locked")
	if err := os.MkdirAll(filepath.Join(locked, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(locked, 0o700); err != nil {
			t.Errorf("restore directory permissions: %v", err)
		}
	})
	return root
}
