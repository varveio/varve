// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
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
	}, false, false)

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
	}, false, false)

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
	view := newDuView(items, false, false)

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

	rows, _, _ := newDuView(items, true, true).rows(duViewRows)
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
	s := session{app: &app{host: thisHost(), screen: screen{width: 80}}}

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

	rows, _, _ := newDuView(items, true, true).rows(duViewRows)
	if len(rows) != 3 || rows[1].Name != "small" || !rows[1].BytesUnknown || !rows[1].ObjectsUnknown ||
		!rows[2].Fold || rows[2].More != 1 || rows[2].BytesUnknown || rows[2].Bytes != 0 {
		t.Fatalf("want a row with unknown figures and a known-zero singleton fold, got %+v", rows)
	}
	items[2].Subtree.AllocatedBytes = new(int64(4096))
	items[2].Subtree.FileCount = new(int64(1))
	rows, _, _ = newDuView(items, true, true).rows(duViewRows)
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
	}, false, false)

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
	}, false, false)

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

// TestDuViewFitsTheTerminalsHeight gives the view 20 rows on a terminal
// whose height is unknown, whatever its notes, what leaves room for the
// source line, the header, the notes and the prompt on a known one, and
// never fewer than the total and the largest few.
func TestDuViewFitsTheTerminalsHeight(t *testing.T) {
	for _, c := range []struct{ height, notes, rows int }{{0, 7, 20}, {24, 0, 21}, {24, 7, 14}, {50, 7, 40}, {10, 0, 7}, {3, 0, 7}} {
		a := &app{host: thisHost(), screen: screen{height: c.height}}
		if got := a.duViewFits(c.notes); got != c.rows {
			t.Errorf("rows on a terminal of %d lines with %d lines of notes = %d, want %d", c.height, c.notes, got, c.rows)
		}
	}
}

func TestDuViewSlashlessPrefixChildren(t *testing.T) {
	var stdout bytes.Buffer
	command := &cobra.Command{}
	command.SetOut(&stdout)
	s := &session{app: &app{host: thisHost(), format: formatTable, flags: globals{noColor: true}, screen: screen{width: 100, outTerminal: true}}, command: command}
	slug := "sample"
	bucket := apiv1.Storage{ID: "bk_d6jc2u0fctc5g3p2m7hg", Slug: &slug, Kind: apiv1.StorageKindBucket}
	at := resolved{storage: bucket, path: "key"}

	total := largestItem(at.path, apiv1.EntryKindPrefix, 3072, 3, 2, "", 0)
	runOn := largestItem(at.path+"abc/", apiv1.EntryKindPrefix, 2048, 2, 2, "", 0)
	runOn.Registered = true
	below := largestItem(at.path+"/", apiv1.EntryKindPrefix, 1024, 1, 1, "", 0)
	usage := apiv1.PathUsage{Path: at.path, Coverage: apiv1.CoverageFull, Largest: &[]apiv1.UsageLargestEntry{total, runOn, below}}
	if err := s.writeDu(t.Context(), time.Time{}, at, usage, false, nil, func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	want := "Inventory as of 0001-01-01 00:00 UTC · 0s ago\n" +
		"    size  files  share                        REG  path\n" +
		"3.00 KiB      3   100%  ████████████████████       sample:key\n" +
		"2.00 KiB      2  66.7%  █████████████▎        yes    keyabc/\n" +
		"1.00 KiB      1  33.3%  ██████▋                      key/\n"
	if got := stdout.String(); got != want {
		t.Errorf("view = %q, want %q", got, want)
	}
}

// TestDuDrawsTheView draws the adaptive view of each kind of answer, on
// a terminal: the tree of the largest items with COST/MO and REG, its
// dates in UTC whatever the local zone, its folds, the lower bounds of an
// incomplete listing, and the source line that says once when a row shown
// is newer than the listing; COST/MO and its notes only where the
// terminal is wide enough.
func TestDuDrawsTheView(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	zone := time.Local
	time.Local = time.FixedZone("EST", -5*60*60)
	t.Cleanup(func() { time.Local = zone })
	bucket := ok(`{
		"classes": [
			{"estimated_storage_cost": {"billable_bytes": 855360, "monthly_usd": "0.000010", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "STANDARD_IA", "subtree": {"file_count": 6, "size_bytes": 332087}},
			{"estimated_storage_cost": {"billable_bytes": 2510, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "STANDARD", "subtree": {"file_count": 3, "size_bytes": 2510}},
			{"estimated_storage_cost": {"billable_bytes": 41960, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "GLACIER", "subtree": {"file_count": 1, "size_bytes": 1000}},
			{"estimated_storage_cost": {"billable_bytes": 131072, "monthly_usd": "0.000001", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "ONEZONE_IA", "subtree": {"file_count": 1, "size_bytes": 50}},
			{"estimated_storage_cost": {"billable_bytes": 0, "unpriced_bytes": 3, "unpriced_objects": 1}, "subtree": {"file_count": 1, "size_bytes": 3}}
		],
		"coverage": "full",
		"estimated_storage_cost": {"billable_bytes": 1030902, "monthly_usd": "0.000012", "price_basis": "provider", "unpriced_bytes": 3, "unpriced_objects": 1},
		"folder_markers": 1,
		"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0",
		"kind": "prefix",
		"largest": [
			{"entry_count": 5, "estimated_storage_cost": {"billable_bytes": 1030902, "monthly_usd": "0.000012", "price_basis": "provider", "unpriced_bytes": 3, "unpriced_objects": 1}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "path": "", "registered": true, "subtree": {"file_count": 12, "size_bytes": 335650}},
			{"entry_count": 4, "estimated_storage_cost": {"billable_bytes": 593716, "monthly_usd": "0.000007", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "path": "ia/", "registered": true, "subtree": {"file_count": 5, "size_bytes": 332582}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 200000, "monthly_usd": "0.000002", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "path": "ia/large", "registered": false, "subtree": {"file_count": 1, "size_bytes": 200000}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 131072, "monthly_usd": "0.000002", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "path": "ia/exact", "registered": false, "subtree": {"file_count": 1, "size_bytes": 131072}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 2000, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "path": "top.txt", "registered": false, "subtree": {"file_count": 1, "size_bytes": 2000}}
		],
		"observed_at": "2026-11-29T09:06:00.000000000Z",
		"path": "",
		"pricing": {"price_basis": "provider", "rates_as_of": "2026-11-24", "service": "aws-s3"},
		"storage_id": "bk_d6jc2u0fctc5g3p2m7hg",
		"subtree": {"file_count": 12, "size_bytes": 335650}
	}`)
	disk := ok(`{
		"classes": [],
		"coverage": "full",
		"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0",
		"kind": "directory",
		"largest": [
			{"entry_count": 2, "kind": "directory", "last_modified_at": "2026-11-29T08:00:00.000000000Z", "path": "data", "registered": false, "subtree": {"allocated_bytes": 90112, "file_count": 2, "size_bytes": 98304}},
			{"entry_count": 1, "kind": "directory", "last_modified_at": "2026-11-29T08:00:00.000000000Z", "path": "data/sparse", "registered": false, "subtree": {"allocated_bytes": 49152, "file_count": 1, "size_bytes": 65536}},
			{"entry_count": 1, "kind": "directory", "last_modified_at": "2026-11-29T08:00:00.000000000Z", "path": "data/sparse/nested", "registered": true, "subtree": {"allocated_bytes": 45056, "file_count": 1, "size_bytes": 65536}},
			{"entry_count": 0, "kind": "file", "last_modified_at": "2026-11-29T08:00:00.000000000Z", "path": "data/sparse/nested/hole", "registered": false, "subtree": {"allocated_bytes": 40960, "file_count": 1, "size_bytes": 65536}},
			{"entry_count": 25, "kind": "directory", "last_modified_at": "2026-11-29T07:00:00.000000000Z", "path": "data/linked", "registered": false, "subtree": {"allocated_bytes": 36864, "file_count": 1, "size_bytes": 32768}},
			{"entry_count": 0, "kind": "file", "last_modified_at": "2026-11-29T07:00:00.000000000Z", "path": "data/linked/left", "registered": false, "subtree": {"allocated_bytes": 32768, "file_count": 1, "size_bytes": 32768}}
		],
		"observed_at": "2026-11-29T09:06:00.000000000Z",
		"path": "data",
		"storage_id": "fs_d6jc2s8fctc5g3p2m7g0",
		"subtree": {"allocated_bytes": 90112, "file_count": 2, "size_bytes": 98304}
	}`)
	mounted := disk
	mounted.body = strings.Replace(disk.body, `"path": "data",`+"\n", `"nested_mount_count": 1, "path": "data",`+"\n", 1)
	unread := ok(`{
		"classes": [],
		"coverage": "truncated",
		"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0",
		"kind": "directory",
		"largest": [
			{"entry_count": 3, "kind": "directory", "last_modified_at": "2026-11-29T08:00:00.000000000Z", "path": "data", "registered": false, "subtree": {"allocated_bytes": 94208, "file_count": 2, "size_bytes": 98304}},
			{"entry_count": 1, "kind": "directory", "last_modified_at": "2026-11-29T08:00:00.000000000Z", "path": "data/sparse", "registered": false, "subtree": {"allocated_bytes": 49152, "file_count": 1, "size_bytes": 65536}},
			{"entry_count": 1, "kind": "directory", "last_modified_at": "2026-11-29T08:00:00.000000000Z", "path": "data/sparse/nested", "registered": true, "subtree": {"allocated_bytes": 45056, "file_count": 1, "size_bytes": 65536}},
			{"entry_count": 0, "kind": "file", "last_modified_at": "2026-11-29T08:00:00.000000000Z", "path": "data/sparse/nested/hole", "registered": false, "subtree": {"allocated_bytes": 40960, "file_count": 1, "size_bytes": 65536}},
			{"entry_count": 25, "kind": "directory", "last_modified_at": "2026-11-29T07:00:00.000000000Z", "path": "data/linked", "registered": false, "subtree": {"allocated_bytes": 36864, "file_count": 1, "size_bytes": 32768}},
			{"entry_count": 0, "kind": "file", "last_modified_at": "2026-11-29T07:00:00.000000000Z", "path": "data/linked/left", "registered": false, "subtree": {"allocated_bytes": 32768, "file_count": 1, "size_bytes": 32768}},
			{"entry_count": 0, "kind": "directory", "path": "data/locked", "registered": false, "subtree": {"allocated_bytes": 4096, "file_count": 0, "size_bytes": 0}}
		],
		"observed_at": "2026-11-29T09:06:00.000000000Z",
		"path": "data",
		"storage_id": "fs_d6jc2s8fctc5g3p2m7g0",
		"subtree": {"allocated_bytes": 94208, "file_count": 2, "size_bytes": 98304},
		"unread_entries": 1,
		"unread_entries_only": 1
	}`)
	truncated := ok(`{
		"classes": [
			{"estimated_storage_cost": {"billable_bytes": 855360, "monthly_usd": "0.000010", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "STANDARD_IA", "subtree": {"file_count": 6, "size_bytes": 332087}},
			{"estimated_storage_cost": {"billable_bytes": 2510, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "STANDARD", "subtree": {"file_count": 3, "size_bytes": 2510}},
			{"estimated_storage_cost": {"billable_bytes": 41960, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "GLACIER", "subtree": {"file_count": 1, "size_bytes": 1000}},
			{"estimated_storage_cost": {"billable_bytes": 131072, "monthly_usd": "0.000001", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "ONEZONE_IA", "subtree": {"file_count": 1, "size_bytes": 50}},
			{"estimated_storage_cost": {"billable_bytes": 0, "unpriced_bytes": 3, "unpriced_objects": 1}, "subtree": {"file_count": 1, "size_bytes": 3}}
		],
		"coverage": "truncated",
		"estimated_storage_cost": {"billable_bytes": 1030902, "monthly_usd": "0.000012", "price_basis": "provider", "unpriced_bytes": 3, "unpriced_objects": 1},
		"folder_markers": 1,
		"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0",
		"kind": "prefix",
		"largest": [
			{"entry_count": 5, "estimated_storage_cost": {"billable_bytes": 1030902, "monthly_usd": "0.000012", "price_basis": "provider", "unpriced_bytes": 3, "unpriced_objects": 1}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "path": "", "registered": true, "subtree": {"file_count": 12, "size_bytes": 335650}},
			{"entry_count": 4, "estimated_storage_cost": {"billable_bytes": 593716, "monthly_usd": "0.000007", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "path": "ia/", "registered": false, "subtree": {"file_count": 5, "size_bytes": 332582}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 200000, "monthly_usd": "0.000002", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "path": "ia/large", "registered": false, "subtree": {"file_count": 1, "size_bytes": 200000}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 131072, "monthly_usd": "0.000002", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "path": "ia/exact", "registered": false, "subtree": {"file_count": 1, "size_bytes": 131072}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 2000, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "path": "top.txt", "registered": false, "subtree": {"file_count": 1, "size_bytes": 2000}}
		],
		"observed_at": "2026-11-29T09:06:00.000000000Z",
		"path": "",
		"pricing": {"price_basis": "provider", "rates_as_of": "2026-11-24", "service": "aws-s3"},
		"storage_id": "bk_d6jc2u0fctc5g3p2m7hg",
		"subtree": {"file_count": 12, "size_bytes": 335650}
	}`)
	truncatedFolders := ok(`{
		"classes": [
			{"estimated_storage_cost": {"billable_bytes": 855360, "monthly_usd": "0.000010", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "STANDARD_IA", "subtree": {"file_count": 6, "size_bytes": 332087}},
			{"estimated_storage_cost": {"billable_bytes": 2510, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "STANDARD", "subtree": {"file_count": 3, "size_bytes": 2510}},
			{"estimated_storage_cost": {"billable_bytes": 41960, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "GLACIER", "subtree": {"file_count": 1, "size_bytes": 1000}},
			{"estimated_storage_cost": {"billable_bytes": 131072, "monthly_usd": "0.000001", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "ONEZONE_IA", "subtree": {"file_count": 1, "size_bytes": 50}},
			{"estimated_storage_cost": {"billable_bytes": 0, "unpriced_bytes": 3, "unpriced_objects": 1}, "subtree": {"file_count": 1, "size_bytes": 3}}
		],
		"coverage": "truncated",
		"estimated_storage_cost": {"billable_bytes": 1030902, "monthly_usd": "0.000012", "price_basis": "provider", "unpriced_bytes": 3, "unpriced_objects": 1},
		"folder_markers": 1,
		"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0",
		"kind": "prefix",
		"observed_at": "2026-11-29T09:06:00.000000000Z",
		"path": "",
		"pricing": {"price_basis": "provider", "rates_as_of": "2026-11-24", "service": "aws-s3"},
		"storage_id": "bk_d6jc2u0fctc5g3p2m7hg",
		"subtree": {"file_count": 12, "size_bytes": 335650}
	}`)
	fresh := ok(`{
		"classes": [
			{"estimated_storage_cost": {"billable_bytes": 5121, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "STANDARD", "subtree": {"file_count": 4, "size_bytes": 5121}}
		],
		"coverage": "full",
		"estimated_storage_cost": {"billable_bytes": 5121, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0},
		"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0",
		"kind": "prefix",
		"largest": [
			{"entry_count": 3, "estimated_storage_cost": {"billable_bytes": 5121, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T09:06:00.000000000Z", "path": "", "registered": true, "subtree": {"file_count": 4, "size_bytes": 5121}},
			{"entry_count": 2, "estimated_storage_cost": {"billable_bytes": 4096, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T10:00:00.000000000Z", "path": "fresh/", "registered": true, "subtree": {"file_count": 2, "size_bytes": 4096}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 2048, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T10:00:00.000000000Z", "path": "fresh/a", "registered": false, "subtree": {"file_count": 1, "size_bytes": 2048}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 2048, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T10:00:00.000000000Z", "path": "fresh/b", "registered": false, "subtree": {"file_count": 1, "size_bytes": 2048}},
			{"entry_count": 1, "estimated_storage_cost": {"billable_bytes": 1024, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T09:06:00.000000000Z", "path": "older/", "registered": false, "subtree": {"file_count": 1, "size_bytes": 1024}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 1024, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T09:06:00.000000000Z", "path": "older/a", "registered": false, "subtree": {"file_count": 1, "size_bytes": 1024}}
		],
		"observed_at": "2026-11-29T09:06:00.000000000Z",
		"path": "",
		"pricing": {"price_basis": "assumed", "rates_as_of": "2026-11-24", "service": "aws-s3"},
		"row_observed_at": "2026-11-29T09:06:00.000000000Z",
		"storage_id": "bk_d6jc2u0fctc5g3p2m7hg",
		"subtree": {"file_count": 4, "size_bytes": 5121}
	}`)
	folded := ok(`{
		"classes": [
			{"estimated_storage_cost": {"billable_bytes": 5121, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "storage_class": "STANDARD", "subtree": {"file_count": 4, "size_bytes": 5121}}
		],
		"coverage": "full",
		"estimated_storage_cost": {"billable_bytes": 5121, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0},
		"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0",
		"kind": "prefix",
		"largest": [
			{"entry_count": 3, "estimated_storage_cost": {"billable_bytes": 5121, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T09:06:00.000000000Z", "path": "", "registered": true, "subtree": {"file_count": 4, "size_bytes": 5121}},
			{"entry_count": 2, "estimated_storage_cost": {"billable_bytes": 4096, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T09:06:00.000000000Z", "path": "fresh/", "registered": true, "subtree": {"file_count": 2, "size_bytes": 4096}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 2048, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T09:06:00.000000000Z", "path": "fresh/a", "registered": false, "subtree": {"file_count": 1, "size_bytes": 2048}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 2048, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T09:06:00.000000000Z", "path": "fresh/b", "registered": false, "subtree": {"file_count": 1, "size_bytes": 2048}},
			{"entry_count": 1, "estimated_storage_cost": {"billable_bytes": 1024, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T09:06:00.000000000Z", "path": "older/", "registered": false, "subtree": {"file_count": 1, "size_bytes": 1024}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 1024, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T09:06:00.000000000Z", "path": "older/a", "registered": false, "subtree": {"file_count": 1, "size_bytes": 1024}},
			{"entry_count": 1, "estimated_storage_cost": {"billable_bytes": 1, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "prefix", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T10:00:00.000000000Z", "path": "tiny/", "registered": true, "subtree": {"file_count": 1, "size_bytes": 1}},
			{"entry_count": 0, "estimated_storage_cost": {"billable_bytes": 1, "monthly_usd": "0.000000", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}, "kind": "object", "last_modified_at": "2026-01-01T00:00:00.000000000Z", "observed_at": "2026-11-29T10:00:00.000000000Z", "path": "tiny/a", "registered": false, "subtree": {"file_count": 1, "size_bytes": 1}}
		],
		"observed_at": "2026-11-29T09:06:00.000000000Z",
		"path": "",
		"pricing": {"price_basis": "assumed", "rates_as_of": "2026-11-24", "service": "aws-s3"},
		"row_observed_at": "2026-11-29T09:06:00.000000000Z",
		"storage_id": "bk_d6jc2u0fctc5g3p2m7hg",
		"subtree": {"file_count": 4, "size_bytes": 5121}
	}`)

	for _, tc := range []struct {
		name  string
		usage standInAnswer
		args  []string
		width int
		want  commandRun
	}{
		{"a Bucket", bucket, []string{"du", "archive:"}, 120, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"    size  files  share                        newest          COST/MO  REG  path\n" +
				" 328 KiB     12   100%  ████████████████████  2026-01-01 UTC      ≥$0  yes  archive:\n" +
				" 325 KiB      5  99.1%  ███████████████████▊  2026-01-01          <$1  yes    ia/\n" +
				" 195 KiB      1  59.6%  ███████████▉          2026-01-01          <$1           large\n" +
				" 128 KiB      1  39.1%  ███████▊              2026-01-01          <$1           exact\n" +
				"1.47 KiB      3   0.4%                                            <$1           (2 more)\n" +
				"3.00 KiB      7   0.9%  ▏                                         ≥$0         (4 more)\n",
			stderr: "note: 1 folder marker under archive: is counted in FILES\n" +
				"note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
				"note: ≥ covers only the priced part at the rates used.\n" +
				"note: 1 file, 3 B under archive: have no price and are not in COST/MO\n",
		}},
		{"a Bucket in wide", bucket, []string{"du", "archive:", "-o", "wide"}, 120, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"    size  files  share                        newest          COST/MO  REG  path\n" +
				" 328 KiB     12   100%  ████████████████████  2026-01-01 UTC      ≥$0  yes  archive:\n" +
				" 325 KiB      5  99.1%  ███████████████████▊  2026-01-01          <$1  yes    ia/\n" +
				" 195 KiB      1  59.6%  ███████████▉          2026-01-01          <$1           large\n" +
				" 128 KiB      1  39.1%  ███████▊              2026-01-01          <$1           exact\n" +
				"1.47 KiB      3   0.4%                                            <$1           (2 more)\n" +
				"3.00 KiB      7   0.9%  ▏                                         ≥$0         (4 more)\n",
			stderr: "note: 1 folder marker under archive: is counted in FILES\n" +
				"note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
				"note: ≥ covers only the priced part at the rates used.\n" +
				"note: 1 file, 3 B under archive: have no price and are not in COST/MO\n",
		}},
		{"a Bucket without a header", bucket, []string{"du", "archive:", "--no-header"}, 120, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				" 328 KiB     12   100%  ████████████████████  2026-01-01 UTC      ≥$0  yes  archive:\n" +
				" 325 KiB      5  99.1%  ███████████████████▊  2026-01-01          <$1  yes    ia/\n" +
				" 195 KiB      1  59.6%  ███████████▉          2026-01-01          <$1           large\n" +
				" 128 KiB      1  39.1%  ███████▊              2026-01-01          <$1           exact\n" +
				"1.47 KiB      3   0.4%                                            <$1           (2 more)\n" +
				"3.00 KiB      7   0.9%  ▏                                         ≥$0         (4 more)\n",
			stderr: "note: 1 folder marker under archive: is counted in FILES\n" +
				"note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
				"note: ≥ covers only the priced part at the rates used.\n" +
				"note: 1 file, 3 B under archive: have no price and are not in COST/MO\n",
		}},
		{"a terminal too narrow for COST/MO", bucket, []string{"du", "archive:"}, 20, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"    size  files  path\n" +
				" 328 KiB     12  a…:\n" +
				" 325 KiB      5    …\n" +
				" 195 KiB      1      …\n" +
				" 128 KiB      1      …\n" +
				"1.47 KiB      3      …\n" +
				"3.00 KiB      7    …\n",
			stderr: "note: 1 folder marker under archive: is counted in FILES\n" +
				"note: 1 file, 3 B under archive: have no price and are not in COST/MO\n",
		}},
		{"a Filesystem folder", disk, []string{"du", "work:data"}, 120, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				" on disk  files  share                        newest          REG  path\n" +
				"88.0 KiB      2   100%  ████████████████████  2026-11-29 UTC       work:data\n" +
				"48.0 KiB      1  54.5%  ██████████▉           2026-11-29      yes    sparse/nested/hole\n" +
				"36.0 KiB      1  40.9%  ████████▏             2026-11-29             linked/\n" +
				"32.0 KiB      1  36.4%  ███████▎              2026-11-29               left\n" +
				"                                                                       (24 more)\n",
		}},
		{"a Filesystem folder with another disk in it", mounted, []string{"du", "work:data"}, 120, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				" on disk  files  share                        newest          REG  path\n" +
				"88.0 KiB      2   100%  ████████████████████  2026-11-29 UTC       work:data\n" +
				"48.0 KiB      1  54.5%  ██████████▉           2026-11-29      yes    sparse/nested/hole\n" +
				"36.0 KiB      1  40.9%  ████████▏             2026-11-29             linked/\n" +
				"32.0 KiB      1  36.4%  ███████▎              2026-11-29               left\n" +
				"                                                                       (24 more)\n",
			stderr: "note: 1 folder here is on another disk and is not counted\n",
		}},
		{"unread entries alone", unread, []string{"du", "work:data"}, 120, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				" on disk  files  share                        newest          REG  path\n" +
				"92.0 KiB      2   100%  ████████████████████  2026-11-29 UTC       work:data\n" +
				"48.0 KiB      1  52.2%  ██████████▍           2026-11-29      yes    sparse/nested/hole\n" +
				"36.0 KiB      1  39.1%  ███████▊              2026-11-29             linked/\n" +
				"32.0 KiB      1  34.8%  ██████▉               2026-11-29               left\n" +
				"                                                                       (24 more)\n" +
				"4.00 KiB      0   4.3%  ▊                     -                      locked/\n",
			stderr: "note: 1 entry could not be read in this inventory\n",
		}},
		{"an incomplete listing", truncated, []string{"du", "archive:"}, 120, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"     size  files  share                        newest          COST/MO  REG  path\n" +
				" ≥328 KiB    ≥12   100%  ████████████████████  2026-01-01 UTC      ≥$0  yes  archive:\n" +
				" ≥325 KiB     ≥5  99.1%  ███████████████████▊  2026-01-01          ≥$0         ia/\n" +
				" ≥195 KiB     ≥1  59.6%  ███████████▉          2026-01-01          ≥$0           large\n" +
				" ≥128 KiB     ≥1  39.1%  ███████▊              2026-01-01          ≥$0           exact\n" +
				"≥1.47 KiB     ≥3   0.4%                                            ≥$0           (≥2 more)\n" +
				"≥3.00 KiB     ≥7   0.9%  ▏                                         ≥$0         (≥4 more)\n",
			stderr: "note: 1 folder marker under archive: is counted in FILES\n" +
				"warning: the listing is not complete\n" +
				"note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
				"note: ≥ covers only the priced part at the rates used.\n" +
				"note: ≥1 file, ≥3 B under archive: have no price and are not in COST/MO\n",
		}},
		{"an incomplete listing in wide into a pipe", truncatedFolders, []string{"du", "archive:", "-o", "wide"}, 0, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"PATH      FILES        SIZE  COST/MO  ALLOCATED  COVERAGE   UNPRICED\n" +
				"archive:    ≥12  ≥327.8 KiB      ≥$0          —  truncated  ≥1 file, ≥3 B\n",
			stderr: "note: 1 folder marker under archive: is counted in FILES\n" +
				"warning: the listing is not complete\n" +
				"note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
				"note: ≥ covers only the priced part at the rates used.\n" +
				"note: ≥1 file, ≥3 B under archive: have no price and are not in COST/MO\n",
		}},
		{"a row newer than the listing", fresh, []string{"du", "archive:"}, 120, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@ (some rows are newer)\n" +
				"    size  files  share                        newest          COST/MO  REG  path\n" +
				"5.00 KiB      4   100%  ████████████████████  2026-01-01 UTC     <$1*  yes  archive:\n" +
				"4.00 KiB      2  80.0%  ███████████████▉      2026-01-01         <$1*  yes    fresh/\n" +
				"2.00 KiB      1  40.0%  ███████▉              2026-01-01         <$1*           a\n" +
				"2.00 KiB      1  40.0%  ███████▉              2026-01-01         <$1*           b\n" +
				"1.00 KiB      1  20.0%  ███▉                  2026-01-01         <$1*         older/a\n" +
				"     1 B      1   0.0%                                           <$1*         (1 more)\n",
			stderr: "note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
				"note: * estimated at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ\n",
		}},
		{"a row refreshed inside a fold", folded, []string{"du", "archive:"}, 120, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"    size  files  share                        newest          COST/MO  REG  path\n" +
				"5.00 KiB      4   100%  ████████████████████  2026-01-01 UTC     <$1*  yes  archive:\n" +
				"4.00 KiB      2  80.0%  ███████████████▉      2026-01-01         <$1*  yes    fresh/\n" +
				"2.00 KiB      1  40.0%  ███████▉              2026-01-01         <$1*           a\n" +
				"2.00 KiB      1  40.0%  ███████▉              2026-01-01         <$1*           b\n" +
				"1.00 KiB      1  20.0%  ███▉                  2026-01-01         <$1*         older/a\n" +
				"     1 B      1   0.0%                                           <$1*         (1 more)\n",
			stderr: "note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
				"note: * estimated at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := thisHost()
			if tc.width > 0 {
				h = terminalHost(tc.width, 40)
			}
			server, _ := serveRoutes(t, duRoutes(tc.usage))
			got := runAgainstOn(t, h, server, tc.args...)
			tc.want.stdout = withInventoryAge(tc.want.stdout, got.stdout)
			got.check(t, tc.want)
		})
	}
}

// TestDuViewLeavesItsNotesOnScreen draws a priced Bucket of 30 folders on
// a terminal of 24 lines: the source line, the header, the rows, the
// empty line and the notes under them, wrapped at its width, and the
// prompt fit in it.
func TestDuViewLeavesItsNotesOnScreen(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	const height, width = 24, 80
	item := func(path, kind string, entries, size int) string {
		return fmt.Sprintf(`{"path": %q, "kind": %q, "entry_count": %d, "last_modified_at": "2026-01-01T00:00:00.000000000Z", "subtree": {"file_count": %d, "size_bytes": %d},
			"estimated_storage_cost": {"billable_bytes": %d, "monthly_usd": "0.000001", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0}}`,
			path, kind, entries, max(entries, 1), size, size)
	}
	largest := []string{item("", "prefix", 30, 476160)}
	for i := range 30 {
		largest = append(largest, item(fmt.Sprintf("p%02d/", i), "prefix", 1, 1024*(30-i)), item(fmt.Sprintf("p%02d/a", i), "object", 0, 1024*(30-i)))
	}
	usage := duUsage(duArchiveID, "", `"kind": "prefix", "coverage": "full", "children": [],
		"pricing": {"price_basis": "assumed", "rates_as_of": "2026-11-24", "service": "aws-s3"},
		"subtree": {"file_count": 30, "size_bytes": 476160},
		"estimated_storage_cost": {"billable_bytes": 476160, "monthly_usd": "0.000010", "price_basis": "assumed", "unpriced_bytes": 0, "unpriced_objects": 0},
		"largest": [`+strings.Join(largest, ", ")+`]`)
	server, _ := serveRoutes(t, duRoutes(usage))

	got := runAgainstOn(t, terminalHost(width, height), server, "du", "archive:")
	notes := 1
	for line := range strings.Lines(got.stderr) {
		notes += 1 + max(0, len([]rune(strings.TrimSuffix(line, "\n")))-1)/width
	}
	shown := strings.Count(got.stdout, "\n")
	if got.exit != 0 || notes < 4 || shown+notes+1 > height || shown < 2+7 {
		t.Fatalf("%d lines of view and %d of notes and the prompt on a terminal of %d lines:\n%s%s", shown, notes+1, height, got.stdout, got.stderr)
	}
}

// TestDuViewWritesTheNoteItCounted draws the view on a terminal against a
// server where a refresh lands between two reads of the paths measured
// after the inventory: du reads them once, counts that note's lines into
// the view's height and writes that same note under the rows.
func TestDuViewWritesTheNoteItCounted(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	usage := duUsage(duWorkID, "proj", `"kind": "directory", "coverage": "full", "children": [], "classes": [],
		"subtree": {"file_count": 1, "size_bytes": 4096, "allocated_bytes": 4096},
		"largest": [
			{"path": "proj", "kind": "directory", "entry_count": 1, "registered": false, "subtree": {"file_count": 1, "size_bytes": 4096, "allocated_bytes": 4096}},
			{"path": "proj/run-1", "kind": "file", "entry_count": 0, "registered": true, "subtree": {"file_count": 1, "size_bytes": 4096, "allocated_bytes": 4096}}
		]`)
	routes := duRoutes(usage)
	routes["POST /api/v1/paths/query"] = []standInAnswer{
		ok(`{"items": [{"storage_id": "` + duWorkID + `", "path": "proj/run-1", "observation": {"current_through": "2999-01-01T00:00:00Z"}}], "next_cursor": null, "total": 1}`),
		ok(`{"items": [{"storage_id": "` + duWorkID + `", "path": "proj/run-1", "observation": {"current_through": "2999-01-01T00:00:00Z"}}, {"storage_id": "` + duWorkID + `", "path": "proj/run-2", "observation": {"current_through": "2999-01-01T00:00:00Z"}}], "next_cursor": null, "total": 2}`),
	}
	server, stand := serveRoutes(t, routes)

	got := runAgainstOn(t, terminalHost(120, 40), server, "du", "work:proj")
	const note = "note: 1 registered path here was measured after this inventory (run-1); it does not have its newer figure\n"
	if got.exit != 0 || !strings.Contains(got.stdout, "run-1") || !strings.HasPrefix(got.stderr, note) {
		t.Errorf("du = %+v, want the view and the note %q", got, note)
	}
	if asked := len(stand.queries("POST /api/v1/paths/query")); asked != 1 {
		t.Errorf("%d reads of the paths measured after the inventory, want one", asked)
	}
}
