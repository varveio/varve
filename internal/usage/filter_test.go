// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"sync/atomic"
	"testing"
	"time"
)

// fileCondition is a FileCondition of a test, which reads the tags of
// tags, and a file's facts with facts, and counts the rows it is asked
// about.
type fileCondition struct {
	tags  []string
	facts bool
	match func(FileRow) bool
	calls atomic.Int64
}

func (condition *fileCondition) TagKeys() []string { return condition.tags }

func (condition *fileCondition) ReadsFacts() bool { return condition.facts }

func (condition *fileCondition) MatchesFile(row FileRow) bool {
	condition.calls.Add(1)
	return condition.match(row)
}

// TestTagConditionIsReadOncePerPath reads a condition on tags alone once
// for each registered path and once for the files under none, never for
// each file.
func TestTagConditionIsReadOncePerPath(t *testing.T) {
	rows := []testRow{
		row("a/x", 1, 0, ""), row("a/y", 2, 0, ""), row("a/z", 4, 0, ""),
		row("b/x", 8, 0, ""), row("b/y", 16, 0, ""), row("c/x", 32, 0, ""),
	}
	condition := &fileCondition{tags: []string{"kind"}, match: func(row FileRow) bool {
		kind, tagged := row.Tags["kind"]
		return !tagged || kind == "first"
	}}
	request := Request{Parts: AllParts, Registrations: []Registration{tagged("a/", "first"), tagged("b/", "second")}, Filter: Filter{Condition: condition}}

	result := compute(t, request, rows...)
	if result.Total.Objects != 4 || result.Total.Bytes != 39 {
		t.Fatalf("Total = %+v, want a/ and c/", result.Total)
	}
	if calls := condition.calls.Load(); calls != 3 {
		t.Fatalf("the condition was read %d times, want once for each of a/, b/ and no path", calls)
	}
}

// TestConditionReadsAFilesFacts reads a condition on a file's facts for
// each file, with the facts it has: its extension in lower case through a
// compression suffix, no length when it is unknown, and no modification
// time when it is undated; one dated after the run keeps its time. A range
// keeps no file without the figure or time, and a condition that holds
// without one keeps it.
func TestConditionReadsAFilesFacts(t *testing.T) {
	unsized := testRow{Key: "a/unsized.txt", Size: pointer(unknownLength)}
	rows := []testRow{row("a/x.BAM", 10, 24*time.Hour, ""), row("a/z.bam.gz", 20, 48*time.Hour, ""), row("a/future.cram", 40, -24*time.Hour, ""), unsized}

	for _, test := range []struct {
		name   string
		filter Filter
		want   int64
	}{
		{"ext under OR", Filter{Condition: &fileCondition{facts: true, match: func(row FileRow) bool { return row.Ext == "bam" || row.FileSize == nil }}}, 3},
		{"no modification time", Filter{Condition: &fileCondition{facts: true, match: func(row FileRow) bool { return row.Modified == nil }}}, 1},
		{"a modification range", Filter{Modified: &Range[time.Time]{LT: pointer(published)}}, 2},
		{"any modification time", Filter{Modified: &Range[time.Time]{}}, 3},
		{"a modification range past the run", Filter{Modified: &Range[time.Time]{GTE: pointer(published)}}, 1},
		{"a length range", Filter{FileSize: &Range[int64]{GTE: pointer(int64(0))}}, 3},
		{"no length, or a short one", Filter{Condition: &fileCondition{facts: true, match: func(row FileRow) bool { return row.FileSize == nil || *row.FileSize < 15 }}}, 2},
		{"a shown size range of a Bucket's lengths", Filter{Size: &Range[int64]{LT: pointer(int64(15))}}, 1},
		{"space on disk, which a Bucket's object has none of", Filter{OnDisk: &Range[int64]{}}, 0},
		{"extensions", Filter{Types: []string{"bam", "txt"}}, 3},
		{"no extension", Filter{Types: []string{""}}, 0},
		{"nothing", Filter{Nothing: true}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := compute(t, Request{Parts: AllParts, Filter: test.filter}, rows...)
			if result.Total.Objects != test.want || result.Scoped.Objects != 4 {
				t.Fatalf("Total = %+v, Scoped = %+v, want %d of 4", result.Total, result.Scoped, test.want)
			}
		})
	}
}
