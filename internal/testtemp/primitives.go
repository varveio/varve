// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testtemp

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

const permissionUnavailable = "deny does not stop this user, as root: run the test as a user whom deny stops, not as root"

// IsRoot reports whether the test is running with Unix effective UID zero.
func IsRoot() bool {
	return os.Geteuid() == 0
}

// Home sets the user home for Unix and Windows and selects the given Varve
// home override. An empty override exercises the default home selection.
func Home(t *testing.T, userHome, varveHome string) {
	t.Helper()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	t.Setenv("VARVE_HOME", varveHome)
}

// Unreadable prevents reading a file or listing a directory until cleanup.
// It verifies the denial before use and returns an optional early restore.
func Unreadable(t *testing.T, path string) func() {
	t.Helper()
	return makeUnreadable(t, path, false)
}

// SearchOnly prevents listing a directory while retaining search permission.
func SearchOnly(t *testing.T, path string) {
	t.Helper()
	makeUnreadable(t, path, true)
}

// Unsearchable denies lookup through a directory. The caller must create the
// named child before applying the fixture.
func Unsearchable(t *testing.T, directory, child string) {
	t.Helper()
	info, err := os.Stat(directory)
	if err != nil {
		t.Fatal(err)
	}
	denyFixtureRead(t, directory, info.Mode(), false)

	path := filepath.Join(directory, child)
	_, err = os.Stat(path)
	requirePermissionDenied(t, path, err)
}

func makeUnreadable(t *testing.T, path string, searchable bool) func() {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	restore := denyFixtureRead(t, path, info.Mode(), searchable)

	if info.IsDir() {
		_, err = os.ReadDir(path)
	} else {
		var file *os.File
		file, err = os.Open(path)
		if err == nil {
			err = file.Close()
		}
	}
	requirePermissionDenied(t, path, err)
	return restore
}

func denyFixtureRead(t *testing.T, path string, mode os.FileMode, searchable bool) func() {
	t.Helper()
	restore, err := denyRead(t, path, mode, searchable)
	if err != nil {
		t.Fatal(err)
	}
	return restoreFixture(t, restore)
}

func restoreFixture(t *testing.T, restore func() error) func() {
	t.Helper()
	restoreOnce := sync.OnceFunc(func() {
		if err := restore(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(restoreOnce)
	return restoreOnce
}

func requirePermissionDenied(t *testing.T, path string, err error) {
	t.Helper()
	if err == nil {
		t.Skip(permissionUnavailable)
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("probe permission denial for %q: %v", path, err)
	}
}

// Symlink creates a real symbolic link. It skips when the OS requires a
// privilege the process does not have.
func Symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if symlinkPrivilegeMissing(err) {
			t.Skip("symbolic link fixture: creation privilege unavailable")
		}
		t.Fatal(err)
	}
}

// DirectoryLink creates a link to an existing directory. Tests that inspect
// the exact link kind or its stored target should use Symlink.
func DirectoryLink(t *testing.T, target, link string) {
	t.Helper()
	directoryLink(t, target, link)
}

// Junction makes link a junction to target, an absolute folder that need not
// exist yet. Outside Windows, which has no junctions, it returns
// errors.ErrUnsupported.
func Junction(target, link string) error {
	return junction(target, link)
}
