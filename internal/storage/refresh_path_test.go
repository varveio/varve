// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// TestSettleAppliesTheFirstRuleThatHolds settles one read against six
// registered paths, each kept or written by a different rule: an
// observation that ended after the read is superseded even where the read
// found something; a found path gets the read's observation, stamped with
// its end and source; a path registered before the read began and found
// nothing at is absent; one registered after it began is registered_later;
// one registered after the read captured its paths refuses the settlement,
// so that it is read too, and is not_reached, never absent, once the read
// is not made again. A read that left something out turns
// every path it found nothing at into not_reached.
func TestSettleAppliesTheFirstRuleThatHolds(t *testing.T) {
	began := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	ended := began.Add(time.Minute)
	later := ended.Add(time.Second)
	directory := ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &StatsRecord{Count: 3}}
	read := PathRead{
		StorageID: extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}},
		Path:      "data",
		Source:    ObservationSourceLive,
		BeganAt:   began,
		EndedAt:   ended,
		Captured:  map[string]bool{"data": true, "data/gone": true, "data/new": true, "data/newer": true, "data/sub": true},
		Found:     map[string]ObservationRecord{"data": directory, "data/sub": directory},
	}
	rows := []RegisteredPathState{
		{Path: "data", RegisteredAt: began.Add(-time.Hour)},
		{Path: "data/gone", RegisteredAt: began.Add(-time.Hour)},
		{Path: "data/new", RegisteredAt: began},
		{Path: "data/raced", RegisteredAt: began.Add(-time.Millisecond)},
		{Path: "data/sub", RegisteredAt: began.Add(-time.Hour), ObservedAt: &later},
	}

	if _, err := read.Settle(rows); !errors.Is(err, errPathRegisteredDuringRead) {
		t.Fatalf("a path the read was not asked about = %v, want the read made again", err)
	}
	read.KeepUncaptured = true
	settled, err := read.Settle(rows)
	if err != nil {
		t.Fatal(err)
	}
	if settled.Result.UpdatedCount != 2 || settled.Result.UnchangedCount != 3 || len(settled.Publications) != 2 {
		t.Fatalf("settled = %+v", settled)
	}
	if data := settled.Publications[0]; data.Path != "data" || data.Record.Kind != observation.KindDirectory || !data.Record.ObservedAt.Equal(ended) || data.Record.Source != ObservationSourceLive {
		t.Fatalf("data = %+v, want the read's directory observed at its end", data)
	}
	if gone := settled.Publications[1]; gone.Path != "data/gone" || gone.Record.Kind != observation.KindAbsent || gone.Record.Coverage != observation.CoverageFull || !gone.Record.ObservedAt.Equal(ended) {
		t.Fatalf("data/gone = %+v, want absent", gone)
	}
	want := []UnchangedPath{
		{Path: "data/new", Reason: UnchangedRegisteredLater},
		{Path: "data/raced", Reason: UnchangedNotReached},
		{Path: "data/sub", Reason: UnchangedSuperseded},
	}
	if len(settled.Result.Unchanged) != len(want) {
		t.Fatalf("unchanged = %+v, want %+v", settled.Result.Unchanged, want)
	}
	for index := range want {
		if settled.Result.Unchanged[index] != want[index] {
			t.Fatalf("unchanged = %+v, want %+v", settled.Result.Unchanged, want)
		}
	}

	read.LeftOut = true
	settled, err = read.Settle(rows)
	if err != nil {
		t.Fatal(err)
	}
	for _, unchanged := range settled.Result.Unchanged[:2] {
		if unchanged.Reason != UnchangedNotReached {
			t.Fatalf("a read that left something out: unchanged = %+v, want gone and new not reached", settled.Result.Unchanged)
		}
	}

	read.RequireFull = true
	_, err = read.Settle(rows)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != codeIncompleteCoverage || failure.HTTPStatus() != 422 || failure.Details()["not_reached_count"] != int64(3) || failure.Details()["truncated_count"] != int64(0) {
		t.Fatalf("require_full = %v, want INCOMPLETE_COVERAGE counting three paths not reached", err)
	}
	if got := failure.Details()["reason"]; got != "require_full" {
		t.Errorf("reason = %v, want require_full", got)
	}
}

// TestSettleRefusesAnInventoryReadWithoutItsID holds in Go the rule the
// schema's check admits: an observation from an inventory names it.
func TestSettleRefusesAnInventoryReadWithoutItsID(t *testing.T) {
	read := PathRead{Path: "data", Source: ObservationSourceInventory, Run: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	if _, err := read.Settle([]RegisteredPathState{{Path: "data"}}); err == nil {
		t.Fatal("a read from an inventory without its ID settled")
	}
}

// TestSettleNamesTheFullReadingATruncatedOneReplaces gives the answer the
// time of the path named's earlier observation only when that one was full
// and the read gives the path a truncated one: not for a first reading,
// not when a truncated one is replaced, not when the new one is full, and
// not for a path under the one named.
func TestSettleNamesTheFullReadingATruncatedOneReplaces(t *testing.T) {
	began := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	earlier := began.Add(-time.Hour)
	full := ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull}
	truncated := ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageTruncated}
	cases := []struct {
		name     string
		named    RegisteredPathState
		found    ObservationRecord
		replaced *time.Time
	}{
		{"a partial reading replaces a complete one", RegisteredPathState{ObservedAt: &earlier, Coverage: observation.CoverageFull}, truncated, &earlier},
		{"a partial reading replaces a partial one", RegisteredPathState{ObservedAt: &earlier, Coverage: observation.CoverageTruncated}, truncated, nil},
		{"a complete reading replaces a complete one", RegisteredPathState{ObservedAt: &earlier, Coverage: observation.CoverageFull}, full, nil},
		{"a complete reading replaces a partial one", RegisteredPathState{ObservedAt: &earlier, Coverage: observation.CoverageTruncated}, full, nil},
		{"a first reading, partial", RegisteredPathState{}, truncated, nil},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			named := test.named
			named.Path = "data"
			named.RegisteredAt = earlier
			under := RegisteredPathState{Path: "data/sub", ObservedAt: &earlier, Coverage: observation.CoverageFull, RegisteredAt: earlier}
			read := PathRead{
				Path:     "data",
				Source:   ObservationSourceLive,
				BeganAt:  began,
				EndedAt:  began.Add(time.Minute),
				LeftOut:  true,
				Captured: map[string]bool{"data": true, "data/sub": true},
				Found:    map[string]ObservationRecord{"data": test.found, "data/sub": truncated},
			}

			settled, err := read.Settle([]RegisteredPathState{named, under})
			if err != nil {
				t.Fatal(err)
			}
			got := settled.Result.ReplacedFullObservedAt
			if (got == nil) != (test.replaced == nil) || got != nil && !got.Equal(*test.replaced) {
				t.Fatalf("replaced full observed at = %v, want %v", got, test.replaced)
			}
		})
	}
}
