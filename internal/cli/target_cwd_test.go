// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestRelativeTargetFromLinkedWorkingDirectory checks resolution from the physical directory.
func TestRelativeTargetFromLinkedWorkingDirectory(t *testing.T) {
	root := testtemp.NewDisk(t).Path
	physical := filepath.Join(root, "atlas", "runs")
	if err := os.MkdirAll(physical, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	testtemp.DirectoryLink(t, physical, link)
	t.Chdir(link)
	t.Setenv("PWD", link)

	parsed, err := thisHost().grammar().read("42")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(physical, "42"); parsed.local != want {
		t.Fatalf("relative target = %q, want %q", parsed.local, want)
	}
}
