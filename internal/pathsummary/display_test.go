// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// A file that holds more than half of the bytes has a line of its own,
// after the line of what is outside, and a smaller largest file has none.
func TestDominantFileHasItsOwnLine(t *testing.T) {
	var keys []Example
	for n := range 10 {
		keys = append(keys, Example{Key: fmt.Sprintf("runs/run-%03d.bin", n), Size: 30})
	}
	keys = append(keys, Example{Key: "full_dump.tar", Size: 400})
	_, lines := writeReport(t, keys, TableOptions{})

	want := "  One file is 57% of the bytes: full_dump.tar (400 B)"
	at := slices.Index(lines, want)
	if at < 1 || lines[at-1] != "  Outside the pattern: 1 file · 400 B" {
		t.Fatalf("no dominant-file line after the outside line:\n%s", strings.Join(lines, "\n"))
	}

	keys[len(keys)-1].Size = 300
	_, lines = writeReport(t, keys, TableOptions{})
	if slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "  One file is") }) {
		t.Fatalf("a file of half the bytes or less has a dominant-file line:\n%s", strings.Join(lines, "\n"))
	}

	keys[len(keys)-1].Size = 400
	_, lines = writeReport(t, keys, TableOptions{Truncated: true})
	if slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "  One file is") }) {
		t.Fatalf("a truncated listing has a dominant-file line:\n%s", strings.Join(lines, "\n"))
	}
}

// The inventory of example-wide in acceptance/scenarios/summary.txtar: one
// family of twenty one-byte files is left out by the 15-group limit, and
// the outside line counts its files once.
func TestCappedFamilyIsCountedOutside(t *testing.T) {
	var keys []Example
	for _, name := range []string{"amber", "basil", "cedar", "delta", "ember", "fjord", "grove", "heron", "iris", "juniper", "kelp", "lagoon"} {
		for n := range 20 {
			keys = append(keys, Example{Key: fmt.Sprintf("main/%s/%s-%04d.dat", name, name, n), Size: 1})
		}
	}
	for _, name := range []string{"maple", "nectar", "onyx"} {
		for n := range 6 {
			keys = append(keys, Example{Key: fmt.Sprintf("main/%s/%s-%04d.dat", name, name, n), Size: 200})
		}
	}
	for n := range 4 {
		keys = append(keys, Example{Key: fmt.Sprintf("big/part-%04d.bin", n), Size: 250})
	}
	keys = append(keys, Example{Key: "vault/keys.kdbx", Size: 300}, Example{Key: "vault/ledger.sqlite", Size: 500}, Example{Key: "vault/notes.txt", Size: 100})
	r, lines := writeReport(t, keys, TableOptions{})

	if len(r.Omitted) != 1 || r.Outside.Measure.Count != 23 || r.Outside.Measure.Size != 920 || r.Matched.Count+r.Outside.Measure.Count != r.Total.Count {
		t.Fatalf("omitted %v, outside %+v, covered %+v, total %+v", r.Omitted, r.Outside.Measure, r.Matched, r.Total)
	}
	if !slices.Contains(lines, "  Outside all 15 patterns: 23 files · 920 B · largest share in vault/ (900 B)") {
		t.Fatalf("the outside line does not count the family left out:\n%s", strings.Join(lines, "\n"))
	}
}

// A folder of one file is not offered to be summarized alone; one of two is.
func TestOneFileFolderHasNoAdvice(t *testing.T) {
	var keys []Example
	for n := range 40 {
		keys = append(keys, Example{Key: fmt.Sprintf("runs/run-%03d.bin", n), Size: 10})
	}
	keys = append(keys, Example{Key: "solo/huge.bin", Size: 100}, Example{Key: "pair/a.txt", Size: 50}, Example{Key: "pair/b.csv", Size: 60})
	options := TableOptions{FolderCommand: func(name string) string { return "varve summary archive:" + name + "/" }}
	r, lines := writeReport(t, keys, options)

	if len(r.UncoveredBranches) != 2 {
		t.Fatalf("want hints for solo/ and pair/, have %+v", r.UncoveredBranches)
	}
	report := strings.Join(lines, "\n")
	if strings.Contains(report, "solo/") {
		t.Fatalf("a one-file folder is offered:\n%s", report)
	}
	if !strings.Contains(report, "\n  Outside the pattern: 3 files · 210 B · largest share in pair/ (110 B)\n") || !slices.Contains(lines, "  Next: varve summary archive:pair/") {
		t.Fatalf("a two-file folder is not offered:\n%s", report)
	}
}
