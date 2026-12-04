// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"reflect"
	"testing"
)

func TestCutMiddle(t *testing.T) {
	tests := []struct {
		path  string
		limit int
		want  string
	}{
		{"tmp/runs/42", 20, "tmp/runs/42"},
		{"tmp/a/b/c/runs/42", 14, "tmp/…/runs/42"},
		{"tmp/a/b/c/runs/42", 13, "tmp/…/runs/42"},
		{"tmp/a/b/c/runs/42", 12, "tmp/…/42"},
		{"work:tmp/a/runs/42", 16, "work:tmp/…/42"},
		{"abcdefghijkl", 7, "abc…jkl"},
		{"tmp/abcdefghijkl", 8, "tmp/…jkl"},
		{`ab\u{1B}cdefghijk`, 9, "ab…hijk"},
		{`abcdefghi\u{1B}jk`, 9, "abcd…jk"},
		{`ab\u{1B}cdefghi\u{7}`, 16, `ab\u{1B}…hi\u{7}`},
	}

	for _, test := range tests {
		if got := cutMiddle(test.path, test.limit); got != test.want {
			t.Errorf("cutMiddle(%q, %d) = %q, want %q", test.path, test.limit, got, test.want)
		}
	}
}

func TestFitTable(t *testing.T) {
	tests := []struct {
		name  string
		width int
		want  []string
	}{
		{"fits", 80, []string{"work:tmp/a/b/c/d/runs/42", "work:x"}},
		{"cut to the width", 26, []string{"work:tmp/…/runs/42", "work:x"}},
		{"no narrower than minimumFit", 10, []string{"work:tmp/…/42", "work:x"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rows := [][]string{
				{"PATH", "KIND"},
				{"work:tmp/a/b/c/d/runs/42", "folder"},
				{"work:x", "file"},
			}
			fitTable(rows, 1, []bool{true, false}, test.width)

			got := []string{rows[1][0], rows[2][0]}
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("width %d: %q, want %q", test.width, got, test.want)
			}
			if rows[0][0] != "PATH" || rows[1][1] != "folder" {
				t.Errorf("width %d: changed the header or a column not marked: %q", test.width, rows)
			}
		})
	}
}
