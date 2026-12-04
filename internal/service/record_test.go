// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

func TestRecordHomeIsAbsoluteWhenTheUserHomeIsRelative(t *testing.T) {
	t.Chdir(t.TempDir())
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	testtemp.Home(t, "relative-user-home", "")

	home, err := ResolveHome()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(working, "relative-user-home", ".varveio")
	if string(home) != want {
		t.Fatalf("home = %q, want %q", home, want)
	}

	t.Setenv("VARVE_HOME", "relative-varve-home")
	home, err = ResolveHome()
	if err != nil || string(home) != filepath.Join(working, "relative-varve-home") {
		t.Fatalf("VARVE_HOME home = %q, %v; want it made absolute", home, err)
	}
}

func TestARelativeUserHomeSelectsTheDirectoryItNames(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The shell is in link, which leads to real/a/b: "../user" from there is
	// real/a/user, not the folder beside link.
	for _, directory := range []string{filepath.Join(root, "real", "a", "b"), filepath.Join(root, "real", "a", "user"), filepath.Join(root, "user")} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "link")
	testtemp.Symlink(t, filepath.Join(root, "real", "a", "b"), link)
	t.Chdir(link)
	t.Setenv("PWD", link)
	testtemp.Home(t, "../user", "")

	home, err := ResolveHome()
	if err != nil {
		t.Fatal(err)
	}

	want := filepath.Join(root, "real", "a", "user", ".varveio")
	if string(home) != want {
		t.Fatalf("home = %q, want %q, the directory the relative path reaches", home, want)
	}
}

func TestARelativeUserHomeThatCannotBeReachedSelectsNothing(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// jump leads through locked, which may not be entered: the lookup fails
	// there, though "locked/../user" read as text would reach user. The link
	// is written as text, since joining its parts would remove the detour.
	for _, directory := range []string{filepath.Join(root, "locked", "child"), filepath.Join(root, "user", ".varveio", "db")} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	testtemp.Symlink(t, "locked/../user", filepath.Join(root, "jump"))
	testtemp.Unsearchable(t, filepath.Join(root, "locked"), "child")
	t.Chdir(root)
	testtemp.Home(t, "jump", "")

	if directory, err := namedDirectory("jump"); err == nil {
		t.Fatalf("named directory = %q, want the failure the lookup of the relative path gives", directory)
	}
	if home, err := ResolveHome(); err == nil {
		t.Fatalf("home = %q, want the failure the lookup of the relative path gives", home)
	}
}
