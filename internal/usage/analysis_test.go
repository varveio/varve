// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
)

func TestUsageAnalysisFilteredSubtreeAllocation(t *testing.T) {
	for _, test := range []struct {
		name       string
		allocation *int64
		want       Allocation
	}{
		{"recorded", new(int64(4096)), Allocation{Bytes: 4096, Known: 1}},
		{"missing", nil, Allocation{Missing: 1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			link := listing.Entry{Kind: listing.KindFile, Size: new(int64(12)), AllocatedBytes: test.allocation,
				Links: new(uint32(2)), Device: new(uint64(1)), Inode: new(uint64(2)), Key: []byte("data/a.txt")}
			alias := link
			alias.Key = []byte("data/b.txt")
			other := listing.Entry{Kind: listing.KindFile, Size: new(int64(8)), AllocatedBytes: new(int64(512)),
				Links: new(uint32(1)), Device: new(uint64(1)), Inode: new(uint64(3)), Key: []byte("data/c.csv")}
			run := Run{Objects: WalkedLengths(entryWalker{link, alias, other}, nil)}
			request := Request{Parts: AllParts, Scope: "data/", Components: true, FilesystemMeasures: true, Filter: Filter{Types: []string{"txt"}}}
			got, err := Compute(t.Context(), run, request)
			if err != nil {
				t.Fatal(err)
			}
			want := Measure{Objects: 1, Bytes: 12, Allocation: test.want}
			scoped := want
			scoped.merge(Measure{Objects: 1, Bytes: 8, Allocation: Allocation{Bytes: 512, Known: 1}})
			if got.Total != want || got.Scoped != scoped {
				t.Fatalf("total = %+v, scoped = %+v, want %+v and %+v", got.Total, got.Scoped, want, scoped)
			}
		})
	}
}

func TestUsageKeepsIssuesOnEmptyChildren(t *testing.T) {
	device, otherDevice := uint64(1), uint64(2)
	hidden := localEntry("parent/mount/hidden", 4096, &otherDevice)
	hidden.Size = new(int64(8))
	entries := entryWalker{
		localEntry("parent/", 512, &device),
		localEntry("parent/missing-device/", 512, nil),
		localEntry("parent/mount/", 512, &otherDevice),
		hidden,
	}
	result, err := Compute(t.Context(), Run{Objects: WalkedLengths(entries, NewBounds(entries, &device))}, Request{
		Parts:      AllParts,
		Components: true, FilesystemMeasures: true, ChildDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Scoped.Allocation.Bytes != 512 || result.Scoped.Objects != 0 || !result.UncertainBoundary {
		t.Errorf("scope = %+v, uncertain = %t, want 512 bytes, zero files and uncertain coverage", result.Scoped, result.UncertainBoundary)
	}
	if len(result.Children) != 1 || len(result.Children[0].Children) != 2 {
		t.Fatalf("children = %+v", result.Children)
	}
	children := result.Children[0].Children
	for _, want := range []struct {
		label string
		issue FolderIssue
	}{
		{"parent/missing-device/", FolderUnread},
		{"parent/mount/", FolderNestedMount},
	} {
		index := slices.IndexFunc(children, func(child Folder) bool { return child.Label == want.label })
		if index < 0 || children[index].Issue != want.issue || children[index].Objects != 0 || want.issue == FolderNestedMount && children[index].Allocation != (Allocation{}) {
			t.Errorf("children = %+v, want empty %s with issue %v", children, want.label, want.issue)
		}
	}
}

type panelPathScan struct {
	Scanner
}

func (scan panelPathScan) PanelPath(key string) string {
	if rest, ok := strings.CutPrefix(key, "Residents/"); ok {
		return "/People/" + rest
	}

	return "/" + key
}

func (scan panelPathScan) ScanBatches(ctx context.Context, prefix []byte, _ int, fn func(Batch) error) error {
	return scan.Scanner.ScanBatches(ctx, prefix, 1, fn)
}

func TestLargestFileCutUsesEmittedPath(t *testing.T) {
	var rows []testRow
	for i := range largestFiles - 1 {
		rows = append(rows, row("Middle/"+string(rune('a'+i)), 11, 0, ""))
	}
	rows = append(rows, row("Quarter/j", 10, 0, ""))
	rows = append(rows, row("Residents/\xff", 10, 0, ""))
	run := writeRun(t, rows)
	run.Objects = panelPathScan{Scanner: run.Objects}

	result, err := Compute(t.Context(), run, Request{Parts: AllParts})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Largest[largestFiles-1].Key; got != "Residents/\xff" {
		t.Fatalf("tenth file = %q, want Residents/\\xff (emitted as /People/\\xff)", got)
	}
}

func TestFolderInspectionCutUsesEmittedPath(t *testing.T) {
	var rows []testRow
	for _, name := range []string{"a", "aa", "ab", "b", "c", "d", "e", "foo-bar", "foo"} {
		item := row("parent/"+name+"/file", 10, 31*24*time.Hour, "")
		item.Kind = "file"
		rows = append(rows, item)
	}
	result := compute(t, Request{Parts: AllParts, Scope: "parent/", Components: true, FilesystemMeasures: true}, rows...)

	if got := result.Inspection.NoRecentWrites[inspectionRows-1].Label; got != "parent/foo/" {
		t.Fatalf("eighth folder = %q, want parent/foo/ (emitted as parent/foo)", got)
	}
}
