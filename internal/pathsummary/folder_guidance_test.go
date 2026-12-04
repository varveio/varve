// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"slices"
	"strings"
	"testing"
)

func TestFiveFoldersGetGuidanceInOrder(t *testing.T) {
	// Unrelated names in each folder form no family, so every folder is unexplained.
	keys := []Example{
		{Key: "alpha/kestrel.dat", Size: 1000},
		{Key: "alpha/marmot.log", Size: 1000},
		{Key: "bravo/otter.csv", Size: 900},
		{Key: "bravo/heron.bin", Size: 900},
		{Key: "charlie/badger.txt", Size: 800},
		{Key: "charlie/lynx.json", Size: 800},
		{Key: "delta/osprey.gz", Size: 700},
		{Key: "delta/vole.xml", Size: 700},
		{Key: "echo/wren.tar", Size: 600},
		{Key: "echo/stoat.yaml", Size: 600},
	}
	_, lines := writeReport(t, keys, TableOptions{All: true})

	var got []string
	for _, line := range lines {
		if strings.HasSuffix(line, "covered") {
			got = append(got, line)
		}
	}
	want := []string{
		"  alpha/ · 2 files · 2.0 KiB · 2.0 KiB unexplained · 0% covered",
		"  bravo/ · 2 files · 1.8 KiB · 1.8 KiB unexplained · 0% covered",
		"  charlie/ · 2 files · 1.6 KiB · 1.6 KiB unexplained · 0% covered",
		"  delta/ · 2 files · 1.4 KiB · 1.4 KiB unexplained · 0% covered",
		"  echo/ · 2 files · 1.2 KiB · 1.2 KiB unexplained · 0% covered",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("guidance lines = %q, want %q in:\n%s", got, want, strings.Join(lines, "\n"))
	}
}
