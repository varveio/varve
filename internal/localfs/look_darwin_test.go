// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSpellPathAsksTheMacVolume checks the names a Mac volume stores,
// read with one call each and never by listing a folder: a name typed in
// another case, one whose only cased letter is dotless ı, whose other case
// is another name, a name stored decomposed and typed precomposed, and a
// link's own name, which is not entered. A volume that minds case keeps
// what was typed, as it names nothing else.
func TestSpellPathAsksTheMacVolume(t *testing.T) {
	root := t.TempDir()
	decomposed := "Café"
	for _, folder := range []string{"Lab/Data", "ıData", decomposed, "Target/Below"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("Target", filepath.Join(root, "Lab", "Link")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "lAB")); err != nil {
		t.Skip("this volume minds case; TestSpellPathFollowsThisDisk covers it")
	}

	for path, want := range map[string]string{
		"lab/data":          "Lab/Data",
		"ıdata":             "ıData",
		"café":              decomposed,
		"LAB/link/below":    "Lab/Link/below",
		"Lab/DATA/gone/One": "Lab/Data/gone/One",
	} {
		if got := SpellPath(t.Context(), root, "", path); got != want {
			t.Errorf("SpellPath(%q) = %q; want %q", path, got, want)
		}
	}
}
