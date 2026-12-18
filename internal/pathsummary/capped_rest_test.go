// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

// Where no layout sums a folder of more than 32 folders up, the folders
// view lists those of 5% of the bytes or more, then the other folders
// together and the files directly in the folder, so that the table adds
// up to the scope, then the folder limit.
func TestCappedFolderFallbackAddsUp(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 9))
	words := []string{"alpha", "bravo", "cedar", "delta", "ember", "fjord", "gamma", "harbor", "ivory", "juniper", "kelp", "lumen", "maple", "nectar", "onyx", "prism", "quartz", "raven", "sable", "tundra"}
	exts := []string{".go", ".md", ".json", ".txt", ".bin", ".tsx", ".yaml", ".css", ".png", ".lock"}
	var keys []Example
	for f := range 40 {
		folder := fmt.Sprintf("%s-%s%d", words[random.IntN(len(words))], words[random.IntN(len(words))], f)
		n := 3 + random.IntN(5)
		size := int64(1000)
		if f < 3 {
			n, size = 20, 200_000
		}
		for i := range n {
			name := words[random.IntN(len(words))] + strings.Repeat("_", random.IntN(3)) + words[random.IntN(len(words))] + exts[random.IntN(len(exts))]
			keys = append(keys, Example{Key: fmt.Sprintf("%s/%s/%d%s", folder, words[random.IntN(len(words))], i, name), Size: size + int64(random.IntN(500))})
		}
	}
	keys = append(keys, Example{Key: "top.txt", Size: 77})
	s, lines := writeReport(t, keys, TableOptions{FolderSizes: "varve du archive:runs"})
	if !s.Abstain || !s.FoldersCapped {
		t.Fatalf("abstain %t, capped %t; want a capped folder no pattern sums up", s.Abstain, s.FoldersCapped)
	}
	got := strings.Join(lines, "\n")
	want := strings.Join([]string{
		"      FILES        SIZE  FOLDER (each holds 5% of the bytes or more)",
		"         20     3.8 MiB  tundra-lumen1/",
		"         20     3.8 MiB  alpha-lumen0/",
		"         20     3.8 MiB  maple-gamma2/",
		"  + other folders · 178 files · 218.5 KiB",
		"  1 file directly in this folder · 77 B",
		"  More than 32 folders here. To list them by size: varve du archive:runs",
	}, "\n")
	if !strings.Contains(got, want) {
		t.Errorf("report:\n%s\nwant the lines:\n%s", got, want)
	}

	// With every folder of the answer, the head says how many it names.
	_, lines = writeReport(t, keys, TableOptions{All: true, FolderSizes: "varve du archive:runs"})
	if got, want := strings.Join(lines, "\n"), "      FILES        SIZE  FOLDER (32 of more than 32)"; !strings.Contains(got, want) {
		t.Errorf("report with every folder:\n%s\nwant the head:\n%s", got, want)
	}
}
