// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"unicode"

	"golang.org/x/text/width"
)

// cells is the width of s in terminal columns.
func cells(s string) int {
	n := 0
	for _, r := range s {
		n += cell(r)
	}

	return n
}

// cell gives wide and fullwidth runes two columns and nonspacing marks,
// enclosing marks, format characters and controls zero columns.
func cell(r rune) int {
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) || unicode.IsControl(r) {
		return 0
	}

	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}

	return 1
}
