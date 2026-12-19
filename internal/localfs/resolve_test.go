// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestInspectFilesystemRejectsFinalDirectorySwappedToSymlink(t *testing.T) {
	requireLocatorSyntax(t)
	parent := t.TempDir()
	selected := filepath.Join(parent, "selected")
	outside := filepath.Join(parent, "outside")
	if err := os.Mkdir(selected, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}

	_, err := inspectFilesystem(fileLocator(selected), func(path string) (string, error) {
		if err := os.Rename(selected, selected+"-old"); err != nil {
			return "", err
		}
		testtemp.DirectoryLink(t, outside, selected)

		return filepath.EvalSymlinks(path)
	})
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest {
		t.Fatalf("error = %v", err)
	}
}

func TestInspectFilesystemResolvesAncestorSymlink(t *testing.T) {
	requireLocatorSyntax(t)
	parent := t.TempDir()
	physicalParent := filepath.Join(parent, "physical")
	selected := filepath.Join(physicalParent, "selected")
	if err := os.MkdirAll(selected, 0o700); err != nil {
		t.Fatal(err)
	}

	alias := filepath.Join(parent, "alias")
	testtemp.Symlink(t, physicalParent, alias)

	registration, err := (Inspector{}).InspectFilesystem(fileLocator(filepath.Join(alias, "selected")))
	if err != nil {
		t.Fatal(err)
	}
	if registration.CurrentLocator != fileLocator(selected) {
		t.Fatalf("current locator = %q, want %q", registration.CurrentLocator, fileLocator(selected))
	}
}

// TestSameDirectoryReturnsAFailureToRead compares a directory with a
// recorded locator whose folder is gone, which is another directory, and
// with one whose folder cannot be reached, which is an error, not another
// directory.
func TestSameDirectoryReturnsAFailureToRead(t *testing.T) {
	requireLocatorSyntax(t)
	if testtemp.IsRoot() {
		t.Skip("root reaches a folder whose parent denies it")
	}
	parent := t.TempDir()
	selected := filepath.Join(parent, "selected")
	denied := filepath.Join(parent, "denied")
	for _, folder := range []string{selected, filepath.Join(denied, "inner")} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(denied, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(denied, 0o700) })
	registration := storage.FilesystemRegistration{CurrentLocator: fileLocator(selected)}

	if same, err := (Inspector{}).SameDirectory(registration, fileLocator(filepath.Join(parent, "gone"))); same || err != nil {
		t.Errorf("compared with a folder that is gone = (%t, %v), want (false, nil)", same, err)
	}
	same, err := (Inspector{}).SameDirectory(registration, fileLocator(filepath.Join(denied, "inner")))
	var failure *apierr.Error
	if same || !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable {
		t.Errorf("compared with a folder that cannot be reached = (%t, %v), want UNAVAILABLE", same, err)
	}
}

func fileLocator(path string) string {
	return fileuri.FromPath(path)
}

func requireLocatorSyntax(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("this fixture uses POSIX locators; Windows drive and share locators have separate tests")
	}
}
