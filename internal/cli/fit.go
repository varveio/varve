// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// minimumFit is the narrowest a column is cut to: a path or name cut
// narrower says too little of itself to be worth the space it saves.
const minimumFit = 16

// fitTable cuts the cells of the columns marked in fit, below the header
// row when header is 1, so that the table, with two spaces between columns, is no
// wider than width (api/v1/spec/cli/output-terminal.md#fitting-a-terminal: `tmp/…/runs/42`). The
// widest of those columns gives up its width first, and none is cut below
// its header or minimumFit. A table that is no wider than width, or has no
// such column, is left as it is; one that is still wider when every such
// column is at its narrowest is printed that wide.
func fitTable(rows [][]string, header int, fit []bool, width int) {
	if len(rows) <= header {
		return
	}

	widths := make([]int, len(fit))
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], cells(cell))
		}
	}
	total := 2 * (len(widths) - 1)
	for _, w := range widths {
		total += w
	}

	excess := total - width
	for excess > 0 {
		widest := -1
		for i, w := range widths {
			if fit[i] && w > narrowest(rows, header, i) && (widest < 0 || w > widths[widest]) {
				widest = i
			}
		}
		if widest < 0 {
			break
		}
		widths[widest]--
		excess--
	}

	for i, cut := range fit {
		if !cut {
			continue
		}
		for _, row := range rows[header:] {
			row[i] = cutMiddle(row[i], widths[i])
		}
	}
}

// narrowest is how narrow column i of rows may be cut.
func narrowest(rows [][]string, header, i int) int {
	least := minimumFit
	if header > 0 {
		least = max(least, cells(rows[0][i]))
	}

	return least
}

// renderedEscape is how printable writes a character it escapes.
var renderedEscape = regexp.MustCompile(`^\\u\{[0-9A-F]+\}`)

// cutMiddle cuts path to at most limit terminal cells by putting … in place of
// whole components in its middle: it keeps the first component and as
// many of the last as fit. A path that cannot be cut so is cut in the
// middle of its characters, never inside an escape printable wrote.
func cutMiddle(path string, limit int) string {
	if cells(path) <= limit {
		return path
	}

	parts := strings.Split(path, "/")
	for keep := len(parts) - 2; keep >= 1; keep-- {
		cut := parts[0] + "/…/" + strings.Join(parts[len(parts)-keep:], "/")
		if cells(cut) <= limit {
			return cut
		}
	}

	units := renderedUnits(path)
	if limit < 2 {
		return strings.Join(fitUnits(units, max(limit, 0)), "")
	}
	tail := (limit - 1) / 2
	head := limit - 1 - tail

	front := fitUnits(units, head)
	reversed := slices.Clone(units[len(front):])
	slices.Reverse(reversed)
	back := fitUnits(reversed, tail)
	slices.Reverse(back)

	return strings.Join(front, "") + "…" + strings.Join(back, "")
}

// renderedUnits splits text into what a cut keeps or drops whole: each
// escape printable wrote, and each other character.
func renderedUnits(text string) []string {
	var units []string
	for text != "" {
		size := len(renderedEscape.FindString(text))
		if size == 0 {
			_, size = utf8.DecodeRuneInString(text)
		}
		units = append(units, text[:size])
		text = text[size:]
	}

	return units
}

// fitUnits is the longest run of units from the start that is no wider
// than width terminal cells.
func fitUnits(units []string, width int) []string {
	for i, unit := range units {
		width -= cells(unit)
		if width < 0 {
			return units[:i]
		}
	}

	return units
}
