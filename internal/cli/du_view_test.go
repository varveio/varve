// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/du/tree"

	"github.com/varveio/varve/internal/apiv1"
)

// largestItem is an item of a usage report's largest for the view's tests.
func largestItem(path string, kind apiv1.EntryKind, size, files, entries int64, monthly string, unpriced int64) apiv1.UsageLargestEntry {
	cost := &apiv1.EstimatedStorageCost{BillableBytes: size, UnpricedObjects: unpriced}
	if monthly != "" {
		cost.MonthlyUsd = new(monthly)
	}

	return apiv1.UsageLargestEntry{
		Path:                 path,
		Kind:                 kind,
		Subtree:              apiv1.Measure{SizeBytes: new(size), FileCount: new(files)},
		EntryCount:           entries,
		EstimatedStorageCost: cost,
	}
}

// duViewFigures is each row's name, level, bytes, objects and More.
type duViewFigures struct {
	name           string
	level          int
	bytes, objects int64
	more           int64
}

func figuresOf(rows []tree.Row) []duViewFigures {
	figures := make([]duViewFigures, len(rows))
	for index, row := range rows {
		figures[index] = duViewFigures{row.Name, row.Level, row.Bytes, row.Objects, row.More}
	}

	return figures
}

// TestDuViewKeepsAnObjectAndPrefixApart: a 5-byte object other/ that is
// also the prefix of a 15-byte other/x has a row of its own, with the
// prefix's sums and the mark of the registered other/, and other/x one
// under it; the object at other/ is in no fold.
func TestDuViewKeepsAnObjectAndPrefixApart(t *testing.T) {
	other := largestItem("other/", apiv1.EntryKindObjectAndPrefix, 20, 2, 1, "", 0)
	other.Registered = true
	view := newDuView([]apiv1.UsageLargestEntry{
		largestItem("", apiv1.EntryKindPrefix, 20, 2, 1, "", 0),
		other,
		largestItem("other/x", apiv1.EntryKindObject, 15, 1, 0, "", 0),
	}, false)

	rows, keys, _ := view.rows(duViewRows)
	want := []duViewFigures{
		{"", 0, 20, 2, 0},
		{"other/", 1, 20, 2, 0},
		{"x", 2, 15, 1, 0},
	}
	if got := figuresOf(rows); !slices.Equal(got, want) {
		t.Fatalf("rows = %+v, want %+v", got, want)
	}
	if got := view.markCells(rows, keys); !slices.Equal(got, []string{"", "yes", ""}) {
		t.Fatalf("marks = %q", got)
	}
}

// TestDuViewFoldsOnlyTheHiddenChildrenOfAnObjectAndPrefix: other/ holds
// its own object of 180 bytes ($2) and three children, of which a is shown
// and b and c, each below the view's floor, are folded: the fold is their
// 20 bytes, two objects and $2, not the 200 bytes and $4 that other/
// holds besides a.
func TestDuViewFoldsOnlyTheHiddenChildrenOfAnObjectAndPrefix(t *testing.T) {
	view := newDuView([]apiv1.UsageLargestEntry{
		largestItem("", apiv1.EntryKindPrefix, 1000, 4, 1, "12.000000", 0),
		largestItem("other/", apiv1.EntryKindObjectAndPrefix, 1000, 4, 3, "12.000000", 0),
		largestItem("other/a", apiv1.EntryKindObject, 800, 1, 0, "8.000000", 0),
		largestItem("other/b", apiv1.EntryKindObject, 10, 1, 0, "1.000000", 0),
		largestItem("other/c", apiv1.EntryKindObject, 10, 1, 0, "1.000000", 0),
	}, false)

	rows, keys, held := view.rows(duViewRows)
	want := []duViewFigures{
		{"", 0, 1000, 4, 0},
		{"other/", 1, 1000, 4, 0},
		{"a", 2, 800, 1, 0},
		{"", 2, 20, 2, 2},
	}
	if got := figuresOf(rows); !slices.Equal(got, want) {
		t.Fatalf("rows = %+v, want %+v", got, want)
	}
	if got := view.costCells(rows, keys, held, false, false); !slices.Equal(got, []string{"$12", "$12", "$8", "$2"}) {
		t.Fatalf("COST/MO = %q", got)
	}
	if got := view.costCells(rows, keys, held, true, false); !slices.Equal(got, []string{"$12†", "$12", "$8", "$2"}) {
		t.Fatalf("COST/MO of a tiered TARGET = %q", got)
	}
	if got := view.costCells(rows, keys, held, false, true); !slices.Equal(got, []string{"≥$11", "≥$11", "≥$7", "≥$1"}) {
		t.Fatalf("COST/MO of a bounded view = %q", got)
	}
}

// TestDuViewMarksAnAssumedCost: in a Bucket at an S3-compatible endpoint
// every amount is assumed, so each cell that has one, a fold's among them,
// ends in the mark, and the unknown cell of what has no price has none.
func TestDuViewMarksAnAssumedCost(t *testing.T) {
	items := []apiv1.UsageLargestEntry{
		largestItem("", apiv1.EntryKindPrefix, 1010, 4, 2, "12.000000", 1),
		largestItem("other/", apiv1.EntryKindPrefix, 1000, 3, 3, "12.000000", 0),
		largestItem("other/a", apiv1.EntryKindObject, 800, 1, 0, "8.000000", 0),
		largestItem("other/b", apiv1.EntryKindObject, 10, 1, 0, "2.000000", 0),
		largestItem("other/c", apiv1.EntryKindObject, 10, 1, 0, "2.000000", 0),
		largestItem("d", apiv1.EntryKindObject, 10, 1, 0, "", 1),
	}
	for _, item := range items {
		if item.EstimatedStorageCost.MonthlyUsd != nil {
			item.EstimatedStorageCost.PriceBasis = new(apiv1.PriceBasisAssumed)
		}
	}
	view := newDuView(items, false)

	rows, keys, held := view.rows(duViewRows)
	want := []string{"≥$11*", "$12*", "$8*", "$4*", unknownCell}
	if got := view.costCells(rows, keys, held, false, false); !slices.Equal(got, want) {
		t.Fatalf("COST/MO = %q, want %q (rows %+v)", got, want, figuresOf(rows))
	}
}

// TestDuViewOrdersByDiskSpace ranks a sparse file below a shorter file.
func TestDuViewOrdersByDiskSpace(t *testing.T) {
	items := []apiv1.UsageLargestEntry{
		largestItem("", apiv1.EntryKindDirectory, (1<<20)+24*1024, 3, 3, "", 0),
		largestItem("sparse", apiv1.EntryKindFile, 1<<20, 1, 0, "", 0),
		largestItem("hole-only", apiv1.EntryKindFile, 8*1024, 1, 0, "", 0),
		largestItem("dense", apiv1.EntryKindFile, 16*1024, 1, 0, "", 0),
	}
	items[0].Subtree.AllocatedBytes = new(int64(16384))
	items[1].Subtree.AllocatedBytes = new(int64(4096))
	items[2].Subtree.AllocatedBytes = new(int64(0))
	items[3].Subtree.AllocatedBytes = new(int64(8192))

	rows, _, _ := newDuView(items, true).rows(duViewRows)
	want := []duViewFigures{
		{bytes: 16384, objects: 3},
		{name: "dense", level: 1, bytes: 8192, objects: 1},
		{name: "sparse", level: 1, bytes: 4096, objects: 1},
		{level: 1, bytes: 0, objects: 1, more: 1},
	}
	if got := figuresOf(rows); !slices.Equal(got, want) {
		t.Fatalf("rows = %+v, want %+v", got, want)
	}
}

// TestDuViewBlanksUnknownFoldCells checks the rendered fold of omitted disk entries.
func TestDuViewBlanksUnknownFoldCells(t *testing.T) {
	root := largestItem("", apiv1.EntryKindDirectory, 8192, 31, 31, "", 0)
	root.Subtree.AllocatedBytes = new(int64(8192))
	file := largestItem("large", apiv1.EntryKindFile, 4096, 1, 0, "", 0)
	file.Subtree.AllocatedBytes = new(int64(4096))
	at := resolved{storage: apiv1.Storage{Kind: apiv1.StorageKindFilesystem, Slug: new("disk")}}
	s := session{app: &app{screen: screen{width: 80}}}

	drawing, err := s.drawDuView(at, apiv1.PathUsage{}, []apiv1.UsageLargestEntry{root, file}, duViewRows)
	if err != nil {
		t.Fatal(err)
	}

	body := strings.TrimSuffix(string(drawing.body), "\n")
	got := body[strings.LastIndexByte(body, '\n')+1:]
	const want = "                                           (30 more)"
	if got != want {
		t.Errorf("fold line = %q, want %q", got, want)
	}
}

// TestDuViewUnknownMeasures keeps nulls separate from a known zero.
func TestDuViewUnknownMeasures(t *testing.T) {
	items := []apiv1.UsageLargestEntry{
		largestItem("", apiv1.EntryKindDirectory, 1000, 2, 2, "", 0),
		largestItem("large", apiv1.EntryKindFile, 900, 1, 0, "", 0),
		largestItem("small", apiv1.EntryKindFile, 100, 1, 0, "", 0),
	}
	items[0].Subtree.AllocatedBytes = new(int64(4096))
	items[1].Subtree.AllocatedBytes = new(int64(0))
	items[2].Subtree.FileCount = nil

	rows, _, _ := newDuView(items, true).rows(duViewRows)
	if len(rows) != 3 || rows[1].Name != "small" || !rows[1].BytesUnknown || !rows[1].ObjectsUnknown ||
		!rows[2].Fold || rows[2].More != 1 || rows[2].BytesUnknown || rows[2].Bytes != 0 {
		t.Fatalf("want a row with unknown figures and a known-zero singleton fold, got %+v", rows)
	}
	items[2].Subtree.AllocatedBytes = new(int64(4096))
	items[2].Subtree.FileCount = new(int64(1))
	rows, _, _ = newDuView(items, true).rows(duViewRows)
	if len(rows) != 3 || rows[1].BytesUnknown || rows[1].ObjectsUnknown || rows[1].Bytes != 4096 || rows[1].Objects != 1 {
		t.Fatalf("want the row measured from its entry, got %+v", rows)
	}
}

// TestDuViewFoldWithNoPrice: the fold holds b alone, which has no price,
// so its COST/MO is unknown, not the ≥$0 that its parent's amount less
// a's would give.
func TestDuViewFoldWithNoPrice(t *testing.T) {
	view := newDuView([]apiv1.UsageLargestEntry{
		largestItem("", apiv1.EntryKindPrefix, 910, 2, 2, "1.000000", 1),
		largestItem("a", apiv1.EntryKindObject, 900, 1, 0, "1.000000", 0),
		largestItem("b", apiv1.EntryKindObject, 10, 1, 0, "", 1),
	}, false)

	rows, keys, held := view.rows(duViewRows)
	if got := figuresOf(rows); len(got) != 3 || !rows[2].Fold || got[2].objects != 1 {
		t.Fatalf("rows = %+v, want the total, a and the fold of b", got)
	}
	if got := view.costCells(rows, keys, held, false, false); !slices.Equal(got, []string{"≥$0", "$1", unknownCell}) {
		t.Fatalf("COST/MO = %q", got)
	}
}

// TestDuViewFoldWithNoPriceBelowARoundedParent checks that an unpriced object
// has an unknown folded cost even when the rounded visible costs exceed the total.
func TestDuViewFoldWithNoPriceBelowARoundedParent(t *testing.T) {
	view := newDuView([]apiv1.UsageLargestEntry{
		largestItem("", apiv1.EntryKindPrefix, 49153, 3, 3, "0.000001", 1),
		largestItem("a", apiv1.EntryKindObject, 24576, 1, 0, "0.000001", 0),
		largestItem("b", apiv1.EntryKindObject, 24576, 1, 0, "0.000001", 0),
		largestItem("c", apiv1.EntryKindObject, 1, 1, 0, "", 1),
	}, false)

	rows, keys, held := view.rows(duViewRows)
	if len(rows) != 4 || !rows[3].Fold || rows[3].Objects != 1 {
		t.Fatalf("rows = %+v, want the total, a, b and the fold of c", figuresOf(rows))
	}
	if got := view.costCells(rows, keys, held, false, false); got[3] != unknownCell {
		t.Fatalf("COST/MO = %q, want %q for the fold", got, unknownCell)
	}
}

// TestFoldOfNothingCostsNothing checks that a fold that holds no object,
// none of them unpriced, costs $0 rather than an unknown cost.
func TestFoldOfNothingCostsNothing(t *testing.T) {
	empty := &apiv1.EstimatedStorageCost{MonthlyUsd: new("0.000000")}
	if got := foldCostCell([]*apiv1.EstimatedStorageCost{empty}, nil, 0, false); got != "$0" {
		t.Errorf("COST/MO of a fold of nothing = %q, want $0", got)
	}
}

func TestDuUnknownFileCount(t *testing.T) {
	usage := apiv1.PathUsage{Coverage: apiv1.CoverageTruncated}
	columns := duColumns(usage, apiv1.Storage{Kind: apiv1.StorageKindBucket}, false, false, false, formatTable, time.Time{})
	if got := columns[1].text(duRow{}); got != "—" {
		t.Fatalf("FILES = %q, want — for an unknown count", got)
	}
	if got := columns[1].tsv(duRow{}); !slices.Equal(got, []string{tsvNull}) {
		t.Fatalf("file_count TSV = %q, want null", got)
	}
}

// TestDuViewFitsTheTerminalsHeight gives the view 20 rows on a terminal
// whose height is unknown, whatever its notes, what leaves room for the
// source line, the header, the notes and the prompt on a known one, and
// never fewer than the total and the largest few.
func TestDuViewFitsTheTerminalsHeight(t *testing.T) {
	for _, c := range []struct{ height, notes, rows int }{{0, 7, 20}, {24, 0, 21}, {24, 7, 14}, {50, 7, 40}, {10, 0, 7}, {3, 0, 7}} {
		a := &app{screen: screen{height: c.height}}
		if got := a.duViewFits(c.notes); got != c.rows {
			t.Errorf("rows on a terminal of %d lines with %d lines of notes = %d, want %d", c.height, c.notes, got, c.rows)
		}
	}
}
