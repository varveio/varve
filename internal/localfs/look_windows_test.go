// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsLookRecoversDiskSpellingBeyondMaxPath(t *testing.T) {
	root := t.TempDir()
	folder := root
	for len(folder) <= 260 {
		folder = filepath.Join(folder, strings.Repeat("a", 40))
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "Report.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(root, folder)
	if err != nil {
		t.Fatal(err)
	}
	prefix := filepath.ToSlash(relative) + "/"

	got, err := (Inspector{}).LookAtPath(t.Context(), fileLocator(root), prefix+"report.txt")
	if want := prefix + "Report.txt"; err != nil || got != want {
		t.Fatalf("disk spelling = (%q, %v), want %q", got, err, want)
	}
}
