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

func fileLocator(path string) string {
	return fileuri.FromPath(path)
}

func requireLocatorSyntax(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("this fixture uses POSIX locators; Windows drive and share locators have separate tests")
	}
}
