// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/fileuri"
)

func TestWindowsInspectFilesystemWithSpaceAndNonASCII(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "données partagées")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}

	locator := (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(directory)}).String()
	inspector := Inspector{}
	registration, err := inspector.InspectFilesystem(locator)
	if err != nil {
		t.Fatal(err)
	}
	if same, err := inspector.SameDirectory(registration, locator); registration.CurrentLocator != locator || !same || err != nil {
		t.Fatalf("inspection of %q returned %+v", locator, registration)
	}
}

func TestWindowsInspectFilesystemRefusesSelectedJunction(t *testing.T) {
	parent := t.TempDir()
	target := filepath.Join(parent, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(target, "descendant"), 0o700); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(parent, "junction")
	if output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", junction, target).CombinedOutput(); err != nil {
		t.Fatalf("create junction: %v\n%s", err, output)
	}

	for _, path := range []string{junction, filepath.Join(junction, "descendant")} {
		if _, err := (Inspector{}).InspectFilesystem(fileuri.FromPath(path)); err == nil {
			t.Fatalf("admitted a directory reached through a junction at %q", path)
		}
	}
}
