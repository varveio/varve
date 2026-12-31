// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

func folder(files, size int64, allocated *int64) *storage.ObservationRecord {
	return &storage.ObservationRecord{
		Kind:       observation.KindDirectory,
		Coverage:   observation.CoverageFull,
		Stats:      &storage.StatsRecord{Count: files, SizeBytes: &size, AllocatedBytes: allocated},
		ObservedAt: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC),
	}
}

// unsizedFolder is a folder of files of no recorded length.
func unsizedFolder(files int64, allocated *int64) *storage.ObservationRecord {
	record := folder(files, 0, allocated)
	record.Stats.SizeBytes = nil
	record.Stats.UnsizedFiles = files

	return record
}

func sized(value int64) *int64 { return &value }

func text(value string) *string { return &value }

// figureText prints a figure of a group value, or <nil>.
func figureText(figure *int64) string {
	if figure == nil {
		return "<nil>"
	}

	return fmt.Sprint(*figure)
}

// TestGroupBySubtree is the subtree rule of PathGroup in api/v1/openapi.yaml
// on its own example, a parent of 100 bytes and a child of 40, and its edges.
func TestGroupBySubtree(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}
	member := func(id extid.StorageID, path string, value *string, observation *storage.ObservationRecord) storage.GroupMember {
		return storage.GroupMember{StorageID: id, Path: path, Observation: observation, Values: []*string{value}}
	}

	for _, test := range []struct {
		name     string
		members  []storage.GroupMember
		overlaps bool
		want     string
	}{
		{
			name: "both tagged the same: the outermost alone adds",
			members: []storage.GroupMember{
				member(filesystem, "atlas", text("keep"), folder(10, 100, sized(4096))),
				member(filesystem, "atlas/runs/42", text("keep"), folder(4, 40, sized(1024))),
			},
			want: "keep:2 paths 10 files 100 bytes 4096 allocated",
		},
		{
			name: "parent keep and child scratch: each adds its subtree",
			members: []storage.GroupMember{
				member(filesystem, "atlas", text("keep"), folder(10, 100, sized(4096))),
				member(filesystem, "atlas/runs/42", text("scratch"), folder(4, 40, sized(1024))),
			},
			overlaps: true,
			want:     "keep:1 paths 10 files 100 bytes 4096 allocated scratch:1 paths 4 files 40 bytes 1024 allocated",
		},
		{
			name: "a component that only begins the same is not above",
			members: []storage.GroupMember{
				member(filesystem, "atlas", text("keep"), folder(10, 100, nil)),
				member(filesystem, "atlas-old", text("keep"), folder(4, 40, sized(1024))),
			},
			want: "keep:2 paths 14 files 140 bytes 1024 allocated",
		},
		{
			name: "in a Bucket run is above nothing, runs/ is above runs/42",
			members: []storage.GroupMember{
				member(bucket, "run", text("keep"), folder(1, 5, nil)),
				member(bucket, "runs/", text("keep"), folder(2, 7, nil)),
				member(bucket, "runs/42", text("keep"), folder(1, 3, nil)),
			},
			want: "keep:3 paths 3 files 12 bytes <nil> allocated",
		},
		{
			name: "never refreshed adds nothing, and the null value sorts last",
			members: []storage.GroupMember{
				member(filesystem, "atlas", nil, nil),
				member(filesystem, "notes", text("keep"), nil),
			},
			want: "keep:1 paths <nil> files <nil> bytes <nil> allocated <nil>:1 paths <nil> files <nil> bytes <nil> allocated",
		},
		{
			name: "a measured empty path keeps its zero",
			members: []storage.GroupMember{
				member(filesystem, "empty", text("keep"), folder(0, 0, sized(0))),
				member(filesystem, "notes", text("keep"), nil),
			},
			want: "keep:2 paths 0 files 0 bytes 0 allocated",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			group, err := GroupPaths(test.members, GroupPrices{}, 0, GroupSortSizeBytes, 10)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, value := range group.Values {
				name := "<nil>"
				if value.Value != nil {
					name = *value.Value
				}
				got += fmt.Sprintf(" %s:%d paths %s files %s bytes %s allocated", name, value.PathCount, figureText(value.FileCount), figureText(value.SizeBytes), figureText(value.AllocatedBytes))
			}
			if got[1:] != test.want || group.Overlaps != test.overlaps || group.TotalValues != int64(len(group.Values)) {
				t.Fatalf("got %s, overlaps %v\nwant %s, overlaps %v", got[1:], group.Overlaps, test.want, test.overlaps)
			}
		})
	}
}

// TestGroupBySubtreeCountsTruncatedChild counts two truncated paths under
// one fully refreshed parent with the same value, though their figures do
// not add.
func TestGroupBySubtreeCountsTruncatedChild(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	child := folder(4, 40, nil)
	child.Coverage = observation.CoverageTruncated
	members := []storage.GroupMember{
		{StorageID: filesystem, Path: "atlas", Observation: folder(10, 100, nil), Values: []*string{text("keep")}},
		{StorageID: filesystem, Path: "atlas/runs/42", Observation: child, Values: []*string{text("keep")}},
		{StorageID: filesystem, Path: "atlas/runs/43", Observation: child, Values: []*string{text("keep")}},
	}

	group, err := GroupPaths(members, GroupPrices{}, 0, GroupSortSizeBytes, 10)
	if err != nil {
		t.Fatal(err)
	}

	value := group.Values[0]
	if value.SizeBytes == nil || *value.SizeBytes != 100 || value.TruncatedCount != 2 {
		t.Fatalf("got %+v, want 100 bytes and 2 truncated", value)
	}
}

func TestGroupBySubtreeWithAbsentParent(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	members := []storage.GroupMember{
		{StorageID: filesystem, Path: "atlas", Observation: &storage.ObservationRecord{Kind: observation.KindAbsent}, Values: []*string{text("keep")}},
		{StorageID: filesystem, Path: "atlas/runs", Observation: folder(4, 40, nil), Values: []*string{text("keep")}},
	}

	group, err := GroupPaths(members, GroupPrices{}, 0, GroupSortSizeBytes, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := group.Values[0]; got.FileCount == nil || *got.FileCount != 4 || got.SizeBytes == nil || *got.SizeBytes != 40 || got.UnobservedCount != 0 {
		t.Fatalf("got %+v, want 4 files, 40 bytes and 0 unobserved", got)
	}
}

func TestGroupBySubtreeWithUnknownLength(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	parent := folder(10, 100, nil)
	parent.Stats.SizeBytes = nil
	members := []storage.GroupMember{
		{StorageID: filesystem, Path: "atlas", Observation: parent, Values: []*string{text("keep")}},
		{StorageID: filesystem, Path: "atlas/runs", Observation: folder(4, 40, nil), Values: []*string{text("keep")}},
		{StorageID: filesystem, Path: "atlas/notes", Observation: folder(1, 20, nil), Values: []*string{text("notes")}},
	}

	group, err := GroupPaths(members, GroupPrices{}, 0, GroupSortSizeBytes, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(group.Values) != 2 || group.Values[0].SizeBytes == nil || *group.Values[0].SizeBytes != 20 {
		t.Fatalf("want the known size of 20 bytes first, got %+v", group.Values)
	}
	if got := group.Values[1]; got.FileCount == nil || *got.FileCount != 10 || got.SizeBytes != nil || got.UnobservedCount != 0 || !group.Overlaps {
		t.Fatalf("got %s files, %d unobserved and overlaps %t, want 10 files, null size, 0 unobserved and overlaps true (size: %v)", figureText(got.FileCount), got.UnobservedCount, group.Overlaps, got.SizeBytes)
	}
}

// TestGroupSortPutsUnknownLast puts a value of no known figure after one
// whose figure is 0, before the limit cuts the list: a value no path
// measured, and by size one whose only file has no recorded length, though
// an empty folder is beside that file.
func TestGroupSortPutsUnknownLast(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	members := []storage.GroupMember{
		{StorageID: filesystem, Path: "atlas", Observation: folder(5, 50, nil), Values: []*string{text("a")}},
		{StorageID: filesystem, Path: "notes", Values: []*string{text("b")}},
		{StorageID: filesystem, Path: "boreal", Observation: unsizedFolder(1, nil), Values: []*string{text("c")}},
		{StorageID: filesystem, Path: "zenith", Observation: folder(0, 0, nil), Values: []*string{text("c")}},
		{StorageID: filesystem, Path: "empty", Observation: folder(0, 0, nil), Values: []*string{text("d")}},
	}

	for order, want := range map[GroupSort]string{
		GroupSortSizeBytes: " a d b",
		GroupSortFileCount: " a c d",
	} {
		group, err := GroupPaths(members, GroupPrices{}, 0, order, 3)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, value := range group.Values {
			got += " " + *value.Value
		}
		if got != want || group.TotalValues != 4 {
			t.Errorf("under %s got%s of %d values, want%s of 4", order, got, group.TotalValues, want)
		}
	}
}

// TestGroupSortByFigureShown ranks a value by the figures its paths are
// shown by, added up: a sparse file of a Filesystem by its space on disk
// and an object of a Bucket and a file of a remote Filesystem, which
// records no space on disk, by its length, so that a value of both kinds
// has a sum where allocated_bytes is null. Under size_bytes the same
// values rank by the size of the files, and under allocated_bytes by
// space on disk alone, the Bucket's value, which has none, last.
func TestGroupSortByFigureShown(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}
	remote := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	unmeasured := folder(1, 200<<10, nil)
	unmeasured.Stats.UnmeasuredEntries = 1
	object := func(size int64) *storage.ObservationRecord {
		return &storage.ObservationRecord{Kind: observation.KindObject, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{SizeBytes: &size}}
	}
	members := []storage.GroupMember{
		{StorageID: filesystem, Path: "sparse", Observation: folder(1, 1<<20, sized(0)), Values: []*string{text("mixed")}},
		{StorageID: bucket, Path: "logs", Observation: object(100 << 10), Values: []*string{text("mixed")}},
		{StorageID: filesystem, Path: "dense", Observation: folder(1, 64<<10, sized(64<<10)), Values: []*string{text("disk")}},
		{StorageID: bucket, Path: "cold", Observation: object(500 << 10), Values: []*string{text("bucket")}},
		{StorageID: remote, Path: "warehouse", Remote: true, Observation: unmeasured, Values: []*string{text("remote")}},
	}

	for order, want := range map[GroupSort]string{
		GroupSortShownBytes:     " bucket remote mixed disk",
		GroupSortSizeBytes:      " mixed bucket remote disk",
		GroupSortAllocatedBytes: " disk mixed bucket remote",
	} {
		group, err := GroupPaths(members, GroupPrices{}, 0, order, 10)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, value := range group.Values {
			got += " " + *value.Value
		}
		if got != want {
			t.Errorf("under %s got%s, want%s", order, got, want)
		}
	}
}

// TestGroupByPartitionMeasuredAfterInventory is a path on the partition
// rule whose stored observation is newer than the inventory in use: it adds
// neither the inventory's older figure nor 0, and marks its value a lower
// bound. A path registered after the listing and never refreshed, of which
// the listing has nothing, adds nothing and counts as never refreshed. A
// path read from the inventory itself, or one the listing has, still adds,
// a real 0 and $0 when the listing has it but it owns no file.
func TestGroupByPartitionMeasuredAfterInventory(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}
	listed := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	own := func(files, size int64) *storage.GroupOwn {
		return &storage.GroupOwn{SummaryMeasure: storage.SummaryMeasure{Files: files, SizeBytes: size}, Observed: &listed, Listed: files > 0}
	}
	listedEmpty := own(0, 0)
	listedEmpty.Listed = true
	listedParent := own(0, 0)
	listedParent.Listed = true
	prices := GroupPrices{own: map[*storage.GroupOwn]ownPrice{listedParent: {cost: objprice.Estimate{MonthlyUSD: new(big.Rat)}}}}
	newer := folder(2, 3<<20, nil)
	newer.ObservedAt = listed.Add(time.Minute)
	fromInventory := folder(1, 1<<20, nil)
	fromInventory.ObservedAt = listed
	// A folder refreshed after the listing whose figure was settled into
	// the inventory read: the inventory has it. The same figure settled
	// into another inventory is newer than this one.
	inventory, another := extid.Payload{1}, extid.Payload{2}
	settled := folder(2, 3<<20, nil)
	settled.ObservedAt, settled.Source, settled.InventoryID = listed.Add(time.Minute), storage.ObservationSourceInventory, &inventory
	elsewhere := *settled
	elsewhere.InventoryID = &another
	members := []storage.GroupMember{
		{StorageID: filesystem, Path: "proj/run-6", Observation: settled, Own: own(2, 3<<20), InventoryID: &inventory, Values: []*string{text("max")}},
		{StorageID: filesystem, Path: "proj/run-7", Observation: &elsewhere, Own: own(2, 3<<20), InventoryID: &inventory, Values: []*string{text("sam")}},
		{StorageID: filesystem, Path: "proj/run-1", Observation: newer, Own: own(1, 1<<20), Values: []*string{text("dana")}},
		{StorageID: filesystem, Path: "proj/run-2", Observation: newer, Own: own(0, 0), Values: []*string{text("lee")}},
		{StorageID: filesystem, Path: "proj/run-3", Observation: fromInventory, Own: own(1, 1<<20), Values: []*string{text("lee")}},
		{StorageID: filesystem, Path: "other", Observation: fromInventory, Own: own(0, 0), Values: []*string{nil}},
		// Registered after the listing, never refreshed, nothing listed.
		{StorageID: filesystem, Path: "proj/run-4", RegisteredAt: listed.Add(time.Minute), Own: own(0, 0), Values: []*string{text("kim")}},
		// Registered after the listing, never refreshed, files listed.
		{StorageID: filesystem, Path: "proj/run-5", RegisteredAt: listed.Add(time.Minute), Own: own(1, 1<<20), Values: []*string{text("ash")}},
		// Registered after the listing, never refreshed, an empty directory it lists.
		{StorageID: filesystem, Path: "proj/empty", RegisteredAt: listed.Add(time.Minute), Own: listedEmpty, Values: []*string{text("ivy")}},
		// Registered after the listing, never refreshed, a path whose
		// listed objects all belong to registered paths below it.
		{StorageID: bucket, Path: "logs/", RegisteredAt: listed.Add(time.Minute), Own: listedParent, Values: []*string{text("jo")}},
	}

	group, err := GroupPaths(members, prices, 0, GroupSortPathCount, 10)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]PathGroupValue{}
	for _, value := range group.Values {
		key := "—"
		if value.Value != nil {
			key = *value.Value
		}
		got[key] = value
	}
	if kept := got["max"]; figureText(kept.FileCount) != "2" || figureText(kept.SizeBytes) != "3145728" || kept.TruncatedCount != 0 {
		t.Errorf("max: got %s files, %s bytes, %d truncated; want the inventory's 2, 3145728 and 0", figureText(kept.FileCount), figureText(kept.SizeBytes), kept.TruncatedCount)
	}
	if sam := got["sam"]; sam.FileCount != nil || sam.TruncatedCount != 1 {
		t.Errorf("sam: got %s files, %d truncated; want null and 1", figureText(sam.FileCount), sam.TruncatedCount)
	}
	if dana := got["dana"]; dana.FileCount != nil || dana.SizeBytes != nil || dana.TruncatedCount != 1 || dana.CostUnknownCount != 1 {
		t.Errorf("dana: got %s files, %s bytes, %d truncated, %d uncosted; want null, null, 1, 1", figureText(dana.FileCount), figureText(dana.SizeBytes), dana.TruncatedCount, dana.CostUnknownCount)
	}
	if lee := got["lee"]; figureText(lee.FileCount) != "1" || figureText(lee.SizeBytes) != "1048576" || lee.TruncatedCount != 1 || lee.PathCount != 2 {
		t.Errorf("lee: got %s files, %s bytes, %d truncated of %d paths; want 1, 1048576, 1 of 2", figureText(lee.FileCount), figureText(lee.SizeBytes), lee.TruncatedCount, lee.PathCount)
	}
	if kim := got["kim"]; kim.FileCount != nil || kim.SizeBytes != nil || kim.UnobservedCount != 1 || kim.TruncatedCount != 0 {
		t.Errorf("kim: got %s files, %s bytes, %d unobserved, %d truncated; want null, null, 1, 0", figureText(kim.FileCount), figureText(kim.SizeBytes), kim.UnobservedCount, kim.TruncatedCount)
	}
	if ash := got["ash"]; figureText(ash.FileCount) != "1" || ash.UnobservedCount != 0 {
		t.Errorf("ash: got %s files, %d unobserved; want the listing's 1 and 0", figureText(ash.FileCount), ash.UnobservedCount)
	}
	if ivy := got["ivy"]; figureText(ivy.FileCount) != "0" || figureText(ivy.SizeBytes) != "0" || ivy.UnobservedCount != 0 || ivy.TruncatedCount != 0 {
		t.Errorf("ivy: got %s files, %s bytes, %d unobserved, %d truncated; want a real 0, 0, 0 and 0", figureText(ivy.FileCount), figureText(ivy.SizeBytes), ivy.UnobservedCount, ivy.TruncatedCount)
	}
	if jo := got["jo"]; figureText(jo.FileCount) != "0" || jo.UnobservedCount != 0 || jo.CostUnknownCount != 0 || jo.Cost.MonthlyUSD == nil || jo.Cost.MonthlyUSD.Sign() != 0 {
		t.Errorf("jo: got %s files, %d unobserved, %d uncosted, cost %v; want a real 0, 0, 0 and $0", figureText(jo.FileCount), jo.UnobservedCount, jo.CostUnknownCount, jo.Cost.MonthlyUSD)
	}
	if none := got["—"]; figureText(none.FileCount) != "0" || figureText(none.SizeBytes) != "0" || none.TruncatedCount != 0 {
		t.Errorf("no value: got %s files, %s bytes, %d truncated; want a real 0, 0 and 0", figureText(none.FileCount), figureText(none.SizeBytes), none.TruncatedCount)
	}
}

// TestGroupSizeOfUnknownLengths gives a value and the summary a null size
// where they count files and the length of none is known, whatever else
// adds (Measure, "A sum of what is known"): the 0 of an empty folder is not
// the size of the files beside it.
func TestGroupSizeOfUnknownLengths(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	file := func(size *int64) *storage.ObservationRecord {
		return &storage.ObservationRecord{Kind: observation.KindFile, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{SizeBytes: size}}
	}
	unknown, empty := file(nil), folder(0, 0, nil)

	for _, test := range []struct {
		name  string
		paths []*storage.ObservationRecord
		want  string
	}{
		{"no path adds", []*storage.ObservationRecord{nil}, "<nil> files <nil> bytes 0 unsized"},
		{"an empty folder", []*storage.ObservationRecord{empty}, "0 files 0 bytes 0 unsized"},
		{"an unknown length", []*storage.ObservationRecord{unknown}, "1 files <nil> bytes 1 unsized"},
		{"an unknown length, then an empty folder", []*storage.ObservationRecord{unknown, empty}, "1 files <nil> bytes 1 unsized"},
		{"an empty folder, then an unknown length", []*storage.ObservationRecord{empty, unknown}, "1 files <nil> bytes 1 unsized"},
		{"an empty file and an unknown length", []*storage.ObservationRecord{file(sized(0)), unknown}, "2 files 0 bytes 1 unsized"},
		{"two unknown lengths", []*storage.ObservationRecord{unknown, unknown}, "2 files <nil> bytes 2 unsized"},
		{"16 bytes and an unknown length", []*storage.ObservationRecord{file(sized(16)), unknown}, "2 files 16 bytes 1 unsized"},
		{"16 bytes and an empty folder", []*storage.ObservationRecord{file(sized(16)), empty}, "1 files 16 bytes 0 unsized"},
		{"two empty folders", []*storage.ObservationRecord{empty, empty}, "0 files 0 bytes 0 unsized"},
		{"a folder of an unknown length and a folder of an empty file", []*storage.ObservationRecord{unsizedFolder(1, nil), folder(1, 0, nil)}, "2 files 0 bytes 1 unsized"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var members []storage.GroupMember
			for at, record := range test.paths {
				members = append(members, storage.GroupMember{StorageID: filesystem, Path: fmt.Sprintf("path%d", at), Observation: record, Values: []*string{text("keep")}})
			}
			group, err := GroupPaths(members, GroupPrices{}, 0, GroupSortSizeBytes, 10)
			if err != nil {
				t.Fatal(err)
			}
			summary, err := SummarizePaths(members, GroupPrices{}, 0)
			if err != nil {
				t.Fatal(err)
			}
			for name, value := range map[string]PathGroupValue{"group": group.Values[0], "summary": summary.Values[0]} {
				if got := fmt.Sprintf("%s files %s bytes %d unsized", figureText(value.FileCount), figureText(value.SizeBytes), value.UnsizedFiles); got != test.want {
					t.Errorf("%s = %s, want %s", name, got, test.want)
				}
			}
		})
	}
}

// TestGroupSumsTheKnownValues adds what is known of each path's sizes
// and counts what it leaves out (PathGroup, Sizes): a measured 6 B path
// and one whose only file has no recorded length give 6 B and one unsized
// file, a never-refreshed path is one path of each unknown size, and a
// Bucket path that adds its lengths is one of unknown space on disk, and
// an empty folder adds nothing. Its observation times run from the
// oldest of the paths' to the newest, whatever their order: neither is
// the first or the last observed member.
func TestGroupSumsTheKnownValues(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	unsized := unsizedFolder(1, sized(4096))
	rootless := folder(1, 6, sized(4096))
	rootless.Stats.LeftOut = storage.LeftOut{UnmeasuredEntries: 1}
	object := folder(2, 10, nil)
	object.Kind = observation.KindPrefix
	empty := folder(0, 0, sized(0))
	oldest := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	rootless.ObservedAt = oldest.Add(time.Hour)
	unsized.ObservedAt = oldest.Add(2 * time.Hour)
	object.ObservedAt = oldest
	empty.ObservedAt = oldest.Add(90 * time.Minute)

	group, err := GroupPaths([]storage.GroupMember{
		{StorageID: filesystem, Path: "atlas", Observation: rootless, Values: []*string{text("keep")}},
		{StorageID: filesystem, Path: "boreal", Observation: unsized, Values: []*string{text("keep")}},
		{StorageID: filesystem, Path: "never", Values: []*string{text("keep")}},
		{StorageID: bucket, Path: "runs/", Observation: object, Values: []*string{text("keep")}},
		{StorageID: filesystem, Path: "zenith", Observation: empty, Values: []*string{text("keep")}},
	}, GroupPrices{}, 0, GroupSortSizeBytes, 10)
	if err != nil || len(group.Values) != 1 {
		t.Fatalf("group = (%+v, %v)", group, err)
	}

	value := group.Values[0]
	got := fmt.Sprintf("%s files %s bytes %s allocated, %d unsized %d unmeasured, %d size unknown %d allocation unknown",
		figureText(value.FileCount), figureText(value.SizeBytes), figureText(value.AllocatedBytes),
		value.UnsizedFiles, value.UnmeasuredEntries, value.SizeUnknownCount, value.AllocationUnknownCount)
	if want := "4 files 16 bytes 8192 allocated, 1 unsized 1 unmeasured, 1 size unknown 2 allocation unknown"; got != want {
		t.Fatalf("keep = %s\nwant %s", got, want)
	}
	newest := oldest.Add(2 * time.Hour)
	if value.OldestObservedAt == nil || !value.OldestObservedAt.Equal(oldest) || value.NewestObservedAt == nil || !value.NewestObservedAt.Equal(newest) {
		t.Errorf("keep observed from %v to %v, want from %v to %v", value.OldestObservedAt, value.NewestObservedAt, oldest, newest)
	}
}

// A path of a Bucket with no figures of its own counts in exactly one of
// unobserved_count, without_stored_totals_count and totals_in_ancestor_count, and in
// totals_in_ancestor_count only where the path above that holds its files adds
// them in the answer: where one more file of that path changes the
// answer's files. Generated paths have own totals, own totals measured
// after the inventory, none listed since a registration after it, or none
// of their own, under a holder in any of those states.
func TestGroupCountsEachPathWithNoFiguresOnce(t *testing.T) {
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{3}}}
	listed := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	paths := []string{"", "a/", "a/b/", "a/b/c/", "a/d/", "e/", "e/f/", "e/f/g/"}
	values := []*string{text("x"), text("y"), nil}
	const (
		counted = iota
		measuredAfter
		unlisted
		uncounted
	)
	tally := map[string]int{}
	for seed := range uint64(400) {
		random := rand.New(rand.NewPCG(seed, 23))
		var members []storage.GroupMember
		prices := GroupPrices{own: map[*storage.GroupOwn]ownPrice{}}
		states := map[string]int{}
		for _, path := range paths {
			if random.IntN(4) == 0 {
				continue
			}
			state := random.IntN(4)
			member := storage.GroupMember{StorageID: bucket, Path: path, RegisteredAt: listed.Add(-time.Hour), Values: []*string{values[random.IntN(len(values))]}, Unlisted: random.IntN(5) == 0}
			own := &storage.GroupOwn{SummaryMeasure: storage.SummaryMeasure{Files: 1 + random.Int64N(3), SizeBytes: 10}, Observed: &listed, Listed: true}
			prices.own[own] = ownPrice{cost: objprice.Estimate{MonthlyUSD: new(big.Rat)}}
			switch state {
			case measuredAfter:
				member.Observation = folder(own.Files, own.SizeBytes, nil)
				member.Observation.ObservedAt = listed.Add(time.Minute)
			case unlisted:
				member.RegisteredAt = listed.Add(time.Minute)
				own.Files, own.SizeBytes, own.Listed = 0, 0, false
			case uncounted:
				own = &storage.GroupOwn{Uncounted: true}
				for _, above := range storage.PathAndAbove(bucket, path)[1:] {
					if aboveState, ok := states[above]; ok && aboveState != uncounted {
						own.Holder = text(above)
						break
					}
				}
			}
			member.Own = own
			states[path] = state
			members = append(members, member)
		}

		summary, err := SummarizePaths(members, prices, 0)
		if err != nil {
			t.Fatal(err)
		}
		grouped, err := GroupPaths(members, prices, 0, GroupSortPathCount, len(values))
		if err != nil {
			t.Fatal(err)
		}
		files := func(members []storage.GroupMember) int64 {
			group, err := SummarizePaths(members, prices, 0)
			if err != nil {
				t.Fatal(err)
			}
			if group.Values[0].FileCount == nil {
				return -1
			}
			return *group.Values[0].FileCount
		}
		baseline := files(members)

		var wantAbove, wantUncounted, wantMeasured, wantUnobserved int64
		for _, member := range members {
			switch states[member.Path] {
			case measuredAfter:
				wantMeasured++
			case unlisted:
				wantUnobserved++
			case uncounted:
				adds := false
				if member.Own.Holder != nil {
					bumped := slices.Clone(members)
					for other, holder := range bumped {
						if holder.Path == *member.Own.Holder {
							own := *holder.Own
							own.Files++
							bumped[other].Own = &own
						}
					}
					adds = files(bumped) != baseline
				}
				if adds {
					wantAbove++
					tally["counted above"]++
				} else {
					wantUncounted++
					tally["uncounted"]++
					if member.Own.Holder != nil {
						tally["uncounted under a holder that adds nothing"]++
					}
				}
			}
		}

		for name, group := range map[string]PathGroup{"summary": summary, "grouped": grouped} {
			var got PathCounts
			var unknown int64
			for _, value := range group.Values {
				got.UnobservedCount += value.UnobservedCount
				got.WithoutStoredTotalsCount += value.WithoutStoredTotalsCount
				got.TotalsInAncestorCount += value.TotalsInAncestorCount
				got.TruncatedCount += value.TruncatedCount
				unknown += value.SizeUnknownCount
			}
			if got.TotalsInAncestorCount != wantAbove || got.WithoutStoredTotalsCount != wantUncounted || got.UnobservedCount != wantUnobserved || got.TruncatedCount != wantMeasured || unknown != wantAbove+wantUncounted+wantUnobserved+wantMeasured {
				t.Fatalf("seed %d, %s: %d counted above, %d uncounted, %d unobserved, %d truncated, %d of unknown size; want %d, %d, %d, %d and their sum\nmembers %v", seed, name,
					got.TotalsInAncestorCount, got.WithoutStoredTotalsCount, got.UnobservedCount, got.TruncatedCount, unknown, wantAbove, wantUncounted, wantUnobserved, wantMeasured, states)
			}
		}
	}
	t.Logf("paths with no figures of their own: %v", tally)
}

// groupReader reads a Filesystem's grouped figures as read says.
type groupReader struct {
	InventoryReader
	read func(context.Context) error
}

func (groupReader) ListBucketChildren(context.Context, storage.BucketRecord, BucketChildrenRequest) (BucketChildrenResult, error) {
	return BucketChildrenResult{}, errors.New("no Bucket")
}

func (reader groupReader) ReadGroupOwn(ctx context.Context, _ extid.StorageID, _ storage.GroupInventory) (map[string]*storage.GroupOwn, error) {
	return nil, reader.read(ctx)
}

// TestReadGroupInventoriesRefusals reads the inventory in use of a
// Filesystem for a grouped query: a read that the admitted context ends,
// at a server's limit of a read, answers that context's cause; a listing
// too large for the memory a read keeps is INVENTORY_NOT_USABLE with the
// reason index_too_large; any other failure to read it, with unreadable.
func TestReadGroupInventoriesRefusals(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	inventory := extid.Payload{}
	result := func() storage.PathQueryResult {
		return storage.PathQueryResult{InventoryInUse: map[extid.StorageID]storage.GroupInventory{
			id: {Handle: storage.InventoryHandleRecord{InventoryID: &inventory, Location: "listing"}},
		}}
	}
	errLimit := errors.New("the server's limit")
	limited := storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
		admitted, cancel := context.WithTimeoutCause(ctx, time.Millisecond, errLimit)
		return admitted, cancel, nil
	})

	stalled := &Service{bucketSource: groupReader{read: func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}}}
	if err := stalled.ReadGroupInventories(t.Context(), result(), limited); !errors.Is(err, errLimit) {
		t.Errorf("a read ended at the limit = %v, want the limit's cause", err)
	}

	for _, tc := range []struct {
		err    error
		reason string
	}{
		{fmt.Errorf("%w: too large", storage.ErrIndexLimit), string(storage.UseRefusedIndexLimit)},
		{errors.New("a part is gone"), "unreadable"},
	} {
		failing := &Service{bucketSource: groupReader{read: func(context.Context) error { return tc.err }}}
		err := failing.ReadGroupInventories(t.Context(), result(), nil)
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || refusal.Details()["reason"] != tc.reason {
			t.Errorf("a read failing with %v = %v, want INVENTORY_NOT_USABLE with the reason %s", tc.err, err, tc.reason)
		}
	}
}

// TestGroupAttributesCountsStringSetsAsOther verifies that group_attributes
// numeric aggregation counts float64 and json.Number values in Count/Sum/Min/Max,
// counts []string, string, and bool values in OtherCount, and skips nil.
func TestGroupAttributesCountsStringSetsAsOther(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	members := []storage.GroupMember{
		{StorageID: id, Path: "a", Values: []*string{text("keep")}, Attributes: []any{2.5, []string{"bam", "fastq"}}},
		{StorageID: id, Path: "b", Values: []*string{text("keep")}, Attributes: []any{json.Number("7.5"), "bam"}},
		{StorageID: id, Path: "c", Values: []*string{text("keep")}, Attributes: []any{[]string{"only"}, true}},
		{StorageID: id, Path: "d", Values: []*string{text("keep")}, Attributes: []any{nil, nil}},
	}

	group, err := GroupPaths(members, GroupPrices{}, 0, GroupSortPathCount, 10)
	if err != nil {
		t.Fatalf("GroupPaths = %v", err)
	}
	if len(group.Values) != 1 || len(group.Values[0].Attributes) != 2 {
		t.Fatalf("got %+v, want 1 value with 2 attribute summaries", group.Values)
	}

	first := group.Values[0].Attributes[0]
	wantFirst := AttributeFigures{Count: 2, OtherCount: 1, Sum: 10.0, Min: 2.5, Max: 7.5}
	if first != wantFirst {
		t.Errorf("attr[0] = %+v, want %+v", first, wantFirst)
	}

	second := group.Values[0].Attributes[1]
	wantSecond := AttributeFigures{Count: 0, OtherCount: 3}
	if second != wantSecond {
		t.Errorf("attr[1] = %+v, want %+v", second, wantSecond)
	}
}
