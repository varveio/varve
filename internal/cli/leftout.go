// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/varveio/varve/internal/apiv1"
)

// rowsLeftOut counts the rows of a list whose printed sizes leave something
// out (api/v1/spec/cli/output-coverage.md#report-what-a-printed-size-leaves-out, *Text for people*): those with files of
// no recorded length, which SIZE leaves out, and those with entries of no
// recorded space on disk, which diskColumn leaves out. paths is true when a
// row's ALLOCATED leaves out a path in a Bucket (find --group-by).
type rowsLeftOut struct {
	sized, allocated int64
	diskColumn       string
	paths            bool
}

// count counts a row whose SIZE leaves out unsized files and whose
// diskColumn leaves out unmeasured entries.
func (rows *rowsLeftOut) count(unsized, unmeasured int64) {
	if unsized > 0 {
		rows.sized++
	}
	if unmeasured > 0 {
		rows.allocated++
	}
}

// sizeColumns records the headings of the size columns visible after projection.
type sizeColumns struct {
	length, onDisk bool
}

func shownSizeColumns[T any](format outputFormat, columns []column[T]) sizeColumns {
	var shown sizeColumns
	if format != formatTable && format != formatWide {
		return shown
	}
	for _, col := range columns {
		if col.show != everywhere && !(col.show == wideOnly && format == formatWide) {
			continue
		}
		switch col.header {
		case "SIZE":
			shown.length = true
		case "ON DISK":
			shown.onDisk = true
		}
	}
	return shown
}

// countShown counts the omissions in the displayed figures. In a mixed
// table, SIZE holds the space on disk of the rows disk is true for
// (figureColumns).
func (rows *rowsLeftOut) countShown(shown sizeColumns, list listFigures, disk bool, unsized, unmeasured int64) {
	length := shown.length
	diskColumn := ""
	if shown.onDisk {
		diskColumn = "ON DISK"
	}
	if disk && list.disk && list.size && !list.wide {
		length = false
		if shown.length {
			diskColumn = "SIZE"
		}
	}
	if !disk {
		// Nothing of the storage records space on disk: its size is its figure.
		unmeasured = 0
	}
	if !length {
		unsized = 0
	}
	if diskColumn == "" {
		unmeasured = 0
	}
	if unmeasured > 0 {
		rows.diskColumn = diskColumn
	}
	rows.count(unsized, unmeasured)
}

// noteRowsLeftOut writes the one note of what the rows' sizes leave out,
// with table and wide.
func (s *session) noteRowsLeftOut(rows rowsLeftOut) {
	if s.app.format != formatTable && s.app.format != formatWide {
		return
	}
	entries := "entries"
	if rows.paths {
		entries = "entries or paths"
	}

	sized := rowsHave(rows.sized) + " files with no recorded length, which SIZE leaves out"
	allocated := rowsHave(rows.allocated) + " " + entries + " with no recorded space on disk, which " + rows.diskColumn + " leaves out"
	switch {
	case rows.sized > 0 && rows.allocated > 0:
		s.app.note(s.command, sized+", and "+allocated)
	case rows.sized > 0:
		s.app.note(s.command, sized)
	case rows.allocated > 0:
		s.app.note(s.command, allocated)
	}
}

// rowsHave is "1 row has" or "N rows have".
func rowsHave(count int64) string {
	if count == 1 {
		return "1 row has"
	}
	return FormatCount(count) + " rows have"
}

// notePathRows reports omissions and counted unread entries for an ungrouped
// list of registered paths.
func (s *session) notePathRows(ctx context.Context, list listFigures, columns []column[pathRow], rows []pathRow) {
	shown := shownSizeColumns(s.app.format, columns)
	var counted rowsLeftOut
	for _, row := range rows {
		if row.observation != nil && row.observation.Subtree != nil {
			subtree := row.observation.Subtree
			counted.countShown(shown, list, s.onDisk(ctx, row.storageID), subtree.UnsizedFiles, subtree.UnmeasuredEntries)
		}
	}
	s.noteRowsLeftOut(counted)
	s.notePathsUnreadEntries(rows)
}

// noteMeasureLeftOut writes the one note of what one measurement's Size
// and On disk leave out, as show and inventory show print them: the note
// of du (noteDuLeftOut), under target. A positive count reports omissions
// even when no entry contributed to the sum. disk says that On disk is printed.
func (s *session) noteMeasureLeftOut(target string, unsized, unmeasured int64, disk bool) {
	if s.app.format != formatTable && s.app.format != formatWide {
		return
	}
	if !disk {
		unmeasured = 0
	}

	under := " under " + target
	switch {
	case unsized > 0 && unmeasured > 0:
		s.app.note(s.command, leftOut(unsized, "file", "files", under, "length", "Size")+", and "+leftOut(unmeasured, "entry", "entries", "", "space on disk", "On disk"))
	case unsized > 0:
		s.app.note(s.command, leftOut(unsized, "file", "files", under, "length", "Size"))
	case unmeasured > 0:
		s.app.note(s.command, leftOut(unmeasured, "entry", "entries", under, "space on disk", "On disk"))
	}
}

// leftOutColumns show what a row's subtree leaves out, with an unknown
// count without a subtree. They appear by default only in TSV.
func leftOutColumns[T any](subtree func(T) *apiv1.SubtreeFacts) []column[T] {
	counter := func(header, name string, count func(*apiv1.SubtreeFacts) int64) column[T] {
		return textColumn(header, name, tsvOnly, func(row T) string {
			if facts := subtree(row); facts != nil {
				return FormatCount(count(facts))
			}
			return unknownCell
		}, func(row T) any {
			if facts := subtree(row); facts != nil {
				return count(facts)
			}
			return nil
		})
	}
	return []column[T]{
		counter("UNSIZED", "unsized_files", func(facts *apiv1.SubtreeFacts) int64 { return facts.UnsizedFiles }),
		counter("UNMEASURED", "unmeasured_entries", func(facts *apiv1.SubtreeFacts) int64 { return facts.UnmeasuredEntries }),
	}
}

// subtreeLeftOutColumns are leftOutColumns of a registered path's
// observation.
func subtreeLeftOutColumns() []column[pathRow] {
	return leftOutColumns(func(r pathRow) *apiv1.SubtreeFacts {
		if r.observation == nil {
			return nil
		}
		return r.observation.Subtree
	})
}
