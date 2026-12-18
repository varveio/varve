// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The chromosomes named by letters cannot match chrom{1..22}, and they
// are counted outside the rows.
func TestLetterSpellingsAreOutside(t *testing.T) {
	var keys []Example
	for n := 1; n <= 22; n++ {
		keys = append(keys, Example{Key: fmt.Sprintf("sample.chrom%d.bam", n), Size: 10})
	}
	for _, c := range []string{"X", "Y", "MT"} {
		keys = append(keys, Example{Key: "sample.chrom" + c + ".bam", Size: 10})
	}
	_, lines := writeReport(t, keys, TableOptions{})

	if !slices.Contains(lines, "         22       220 B  sample.chrom{1..22}.bam") {
		t.Fatalf("missing chrom{1..22} row in:\n%s", strings.Join(lines, "\n"))
	}
	if !slices.Contains(lines, "  Outside the pattern: 3 files · 30 B") {
		t.Errorf("chromX, chromY and chromMT are not the files outside:\n%s", strings.Join(lines, "\n"))
	}
}
