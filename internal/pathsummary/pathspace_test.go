// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestReportTellsAnEndSpace checks the summary report
// (api/v1/spec/cli/output-names.md#hostile-names, *Hostile names*): a space that begins or
// ends a component of a template, an example path or a folder name prints
// as \u{20}, and the command to summarize that folder keeps the name as
// it is.
func TestReportTellsAnEndSpace(t *testing.T) {
	var keys []Example
	for n := 1; n <= 6; n++ {
		keys = append(keys, Example{Key: fmt.Sprintf("runs /run-%03d.bin", n), Size: 100})
	}
	_, lines := writeReport(t, keys, TableOptions{})
	report := strings.Join(lines, "\n")

	if !strings.Contains(report, `  runs\u{20}/run-{`) {
		t.Errorf("the template does not print runs\\u{20}/:\n%s", report)
	}
	if !slices.ContainsFunc(lines, func(line string) bool { return strings.HasSuffix(line, "  e.g. runs\\u{20}/run-001.bin") }) {
		t.Errorf("the example does not print runs\\u{20}/run-001.bin:\n%s", report)
	}
	if strings.Contains(report, "runs /") {
		t.Errorf("a component-end space prints as it is:\n%s", report)
	}

	s := Summary{
		Abstain:       true,
		FoldersCapped: true,
		Total:         Measure{Count: 100, Size: 1000},
		Matched:       Measure{Count: 60, Size: 900},
		Outside:       OutsideSummary{Measure: Measure{Count: 40, Size: 100}},
		Inference:     Inference{SampleSize: new(int64(100))},
		Top:           []Row{{Template: "a/part.bin", Measure: Measure{Count: 10, Size: 600}}},
		UncoveredBranches: []BranchHint{
			{Name: "atlas ", Total: Measure{Count: 50, Size: 800}, UnexplainedBytes: 500, Covered: Measure{Count: 20, Size: 300}},
		},
	}
	options := TableOptions{FolderCommand: func(name string) string { return "varve summary 'plain:" + name + "/'" }}
	var out strings.Builder
	if err := WriteTable(&out, s, "plain:", "fixture", options); err != nil {
		t.Fatal(err)
	}

	hint := "         50       800 B  atlas\\u{20}/\n"
	command := "\n  Next: varve summary 'plain:atlas /'\n"
	if !strings.Contains(out.String(), hint) || !strings.Contains(out.String(), command) {
		t.Errorf("want the folder as %q and the command as %q:\n%s", hint, command, out.String())
	}
}

// TestImmediateFolderTellsAnEndSpace checks the folder rows
// (api/v1/spec/cli/output-names.md#hostile-names, *Hostile names*): a folder name that ends
// in a space prints as \u{20}, as the sample path under it does.
func TestImmediateFolderTellsAnEndSpace(t *testing.T) {
	s := Summary{
		Abstain:   true,
		Total:     Measure{Count: 100, Size: 1000},
		Matched:   Measure{Count: 60, Size: 900},
		Outside:   OutsideSummary{Measure: Measure{Count: 40, Size: 100}},
		Inference: Inference{SampleSize: new(int64(100))},
		Folders:   []NamedMeasure{{Name: "docs ", Measure: Measure{Count: 50, Size: 800}}},
	}
	var out strings.Builder
	if err := WriteTable(&out, s, "plain:", "fixture", TableOptions{}); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out.String(), `  docs\u{20}/`+"\n") {
		t.Errorf("the immediate folder does not print docs\\u{20}/:\n%s", out.String())
	}
}

// TestCappedFolderKeepsItsLayout checks that a folder listed among more
// than the answer names keeps its mark, and that Next names it when the
// larger folder above it holds one file.
func TestCappedFolderKeepsItsLayout(t *testing.T) {
	s := Summary{
		Abstain:       true,
		FoldersCapped: true,
		Total:         Measure{Count: 100, Size: 1000},
		Matched:       Measure{Count: 60, Size: 300},
		Outside:       OutsideSummary{Measure: Measure{Count: 40, Size: 700}},
		Inference:     Inference{SampleSize: new(int64(100))},
		Top:           []Row{{Template: "aaa/part-{1}.bin", Measure: Measure{Count: 60, Size: 300}}},
		UncoveredBranches: []BranchHint{
			{Name: "aab", Total: Measure{Count: 1, Size: 500}, UnexplainedBytes: 500},
			{Name: "aaa", Total: Measure{Count: 60, Size: 300}, UnexplainedBytes: 300},
		},
		FolderLayouts: map[string]bool{"aaa": true},
	}
	options := TableOptions{FolderCommand: func(name string) string { return "varve summary plain:" + name + "/" }}
	var out strings.Builder
	if err := WriteTable(&out, s, "plain:", "fixture", options); err != nil {
		t.Fatal(err)
	}

	for _, line := range []string{"         60       300 B  aaa/  · has a pattern\n", "\n  Next: varve summary plain:aaa/\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("missing %q:\n%s", line, out.String())
		}
	}
}
