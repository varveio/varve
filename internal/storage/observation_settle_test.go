// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

func TestShouldReplaceObservation(t *testing.T) {
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)
	t3 := t0.Add(3 * time.Minute)
	t5 := t0.Add(5 * time.Minute)

	invA := extid.Payload{0x0a}
	invB := extid.Payload{0x0b}
	verA := &InventoryVersion{InventoryID: invA, ManifestSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}

	ptr := func(ts time.Time) *time.Time { return &ts }

	cases := []struct {
		name      string
		existing  ExistingObservation
		candidate CandidateObservation
		opts      SettleOptions
		want      bool
	}{
		{
			name:     "unobserved always replaced",
			existing: ExistingObservation{},
			candidate: CandidateObservation{
				ObservedFrom: nil,
				ObservedAt:   t0,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageTruncated,
				Source:       ObservationSourceInventory,
				InventoryID:  &invA,
			},
			want: true,
		},
		{
			name: "slow walk [T1, T5] does not overwrite fast refresh [T2, T3]",
			existing: ExistingObservation{
				ObservedFrom: ptr(t2),
				ObservedAt:   ptr(t3),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   t5,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			want: false,
		},
		{
			name: "fast refresh [T2, T3] replaces slow walk [T1, T5]",
			existing: ExistingObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   ptr(t5),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t2),
				ObservedAt:   t3,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			want: true,
		},
		{
			name: "unknown ObservedFrom (nil) loses to any dated ObservedFrom even with later ObservedAt",
			existing: ExistingObservation{
				ObservedFrom: nil,
				ObservedAt:   ptr(t5),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t0),
				ObservedAt:   t0,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageTruncated,
				Source:       ObservationSourceInventory,
				InventoryID:  &invA,
			},
			want: true,
		},
		{
			name: "dated existing ObservedFrom beats unknown candidate ObservedFrom (nil)",
			existing: ExistingObservation{
				ObservedFrom: ptr(t0),
				ObservedAt:   ptr(t0),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageTruncated,
				Source:       ObservationSourceInventory,
				InventoryID:  &invA,
			},
			candidate: CandidateObservation{
				ObservedFrom: nil,
				ObservedAt:   t5,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			want: false,
		},
		{
			name: "both unknown ObservedFrom (nil) fall through to coverage and ObservedAt",
			existing: ExistingObservation{
				ObservedFrom: nil,
				ObservedAt:   ptr(t2),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageTruncated,
				Source:       ObservationSourceInventory,
			},
			candidate: CandidateObservation{
				ObservedFrom: nil,
				ObservedAt:   t1,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			want: true,
		},
		{
			name: "equal ObservedFrom: full beats truncated even with earlier ObservedAt",
			existing: ExistingObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   ptr(t5),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageTruncated,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   t2,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			want: true,
		},
		{
			name: "equal ObservedFrom: truncated loses to full even with later ObservedAt",
			existing: ExistingObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   ptr(t2),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   t5,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageTruncated,
				Source:       ObservationSourceLive,
			},
			want: false,
		},
		{
			name: "equal ObservedFrom and coverage: later ObservedAt wins",
			existing: ExistingObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   ptr(t2),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   t3,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			want: true,
		},
		{
			name: "equal ObservedFrom and coverage: earlier ObservedAt loses",
			existing: ExistingObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   ptr(t3),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   t2,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			want: false,
		},
		{
			name: "exact tie: live existing beats inventory candidate",
			existing: ExistingObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   ptr(t2),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   t2,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
				InventoryID:  &invA,
			},
			want: false,
		},
		{
			name: "exact tie: live candidate beats inventory existing",
			existing: ExistingObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   ptr(t2),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
				InventoryID:  &invA,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   t2,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			want: true,
		},
		{
			name: "exact tie: live over live replaces (frozen clock)",
			existing: ExistingObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   ptr(t1),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   t1,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			want: true,
		},
		{
			name: "exact tie: inventory over inventory replaces (frozen clock)",
			existing: ExistingObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   ptr(t1),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
				InventoryID:  &invA,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   t1,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
				InventoryID:  &invB,
			},
			want: true,
		},
		{
			name: "sub-microsecond difference truncates to tie",
			existing: ExistingObservation{
				ObservedFrom: ptr(t1.Add(500 * time.Nanosecond)),
				ObservedAt:   ptr(t2.Add(500 * time.Nanosecond)),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t1),
				ObservedAt:   t2,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			want: true,
		},
		{
			name: "same-inventory version restatement (WrittenInto) replaces even newer window",
			existing: ExistingObservation{
				ObservedFrom: ptr(t5),
				ObservedAt:   ptr(t5),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
				InventoryID:  &invA,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t0),
				ObservedAt:   t1,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageTruncated,
				Source:       ObservationSourceInventory,
				InventoryID:  &invA,
			},
			opts: SettleOptions{WrittenInto: verA},
			want: true,
		},
		{
			name: "different inventory does not trigger WrittenInto restatement",
			existing: ExistingObservation{
				ObservedFrom: ptr(t5),
				ObservedAt:   ptr(t5),
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
				InventoryID:  &invB,
			},
			candidate: CandidateObservation{
				ObservedFrom: ptr(t0),
				ObservedAt:   t1,
				Kind:         observation.KindDirectory,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
				InventoryID:  &invA,
			},
			opts: SettleOptions{WrittenInto: verA},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShouldReplaceObservation(tc.existing, tc.candidate, tc.opts); got != tc.want {
				t.Errorf("ShouldReplaceObservation = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestSettleAncestorsWindowAndFindBelow(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)
	t3 := t0.Add(3 * time.Minute)
	invA := InventoryVersion{InventoryID: extid.Payload{1}, ManifestSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}

	ptr := func(ts time.Time) *time.Time { return &ts }
	ancestorDir := func(from, at time.Time) ObservationRecord {
		return ObservationRecord{
			Kind:         observation.KindDirectory,
			Coverage:     observation.CoverageFull,
			ObservedFrom: ptr(from),
			ObservedAt:   at,
			Stats:        &StatsRecord{Count: 5},
		}
	}

	t.Run("W2: parent own read [T1, T1] survives child refreshes [T0, T2] and [T0, T3]", func(t *testing.T) {
		parent := AncestorState{
			Path:         "parent",
			ObservedFrom: ptr(t1),
			ObservedAt:   ptr(t1),
			Kind:         observation.KindDirectory,
			Coverage:     observation.CoverageFull,
			Source:       ObservationSourceLive,
		}
		for _, childEnd := range []time.Time{t2, t3} {
			update := InventoryVersionUpdate{
				Expected:       invA,
				ManifestSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				Read:           PathRead{StorageID: id, Path: "parent/child", BeganAt: childEnd, EndedAt: childEnd},
				FoundBelow:     true,
				Ancestors:      []AncestorObservation{{Path: "parent", Record: ancestorDir(t0, childEnd)}},
			}
			pubs, err := update.SettleAncestors([]AncestorState{parent})
			if err != nil {
				t.Fatalf("childEnd %v: SettleAncestors err = %v", childEnd, err)
			}
			if len(pubs) != 0 {
				t.Fatalf("childEnd %v: publications = %+v, want parent kept", childEnd, pubs)
			}
		}
	})

	t.Run("t0/t1/t2: parent live [T0, T0] replaced by inventory [T1, T2]", func(t *testing.T) {
		parent := AncestorState{
			Path:         "parent",
			ObservedFrom: ptr(t0),
			ObservedAt:   ptr(t0),
			Kind:         observation.KindDirectory,
			Coverage:     observation.CoverageFull,
			Source:       ObservationSourceLive,
		}
		update := InventoryVersionUpdate{
			Expected:       invA,
			ManifestSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			Read:           PathRead{StorageID: id, Path: "parent/child", BeganAt: t2, EndedAt: t2},
			Ancestors:      []AncestorObservation{{Path: "parent", Record: ancestorDir(t1, t2)}},
		}
		pubs, err := update.SettleAncestors([]AncestorState{parent})
		if err != nil {
			t.Fatalf("SettleAncestors err = %v", err)
		}
		if len(pubs) != 1 || pubs[0].Path != "parent" || pubs[0].Record.ObservedFrom == nil || !pubs[0].Record.ObservedFrom.Equal(t1) || !pubs[0].Record.ObservedAt.Equal(t2) {
			t.Fatalf("publications = %+v, want parent replaced with [T1, T2]", pubs)
		}
	})

	t.Run("W3: deleted parent absent [T1, T1] not resurrected by empty child refreshes at [T0, T2] and [T0, T3]", func(t *testing.T) {
		parent := AncestorState{
			Path:         "parent",
			ObservedFrom: ptr(t1),
			ObservedAt:   ptr(t1),
			Kind:         observation.KindAbsent,
			Coverage:     observation.CoverageFull,
			Source:       ObservationSourceLive,
		}
		for _, childEnd := range []time.Time{t2, t3} {
			update := InventoryVersionUpdate{
				Expected:       invA,
				ManifestSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				Read:           PathRead{StorageID: id, Path: "parent/child", BeganAt: childEnd, EndedAt: childEnd},
				FoundBelow:     false,
				Ancestors:      []AncestorObservation{{Path: "parent", Record: ancestorDir(t0, childEnd)}},
			}
			pubs, err := update.SettleAncestors([]AncestorState{parent})
			if err != nil {
				t.Fatalf("childEnd %v: SettleAncestors err = %v", childEnd, err)
			}
			if len(pubs) != 0 {
				t.Fatalf("childEnd %v: publications = %+v, want absent parent preserved", childEnd, pubs)
			}
		}
	})

	t.Run("W3: stale non-folder parent replaced by versioned child refresh with FoundBelow begun at T2 > T1", func(t *testing.T) {
		for _, existingKind := range []observation.Kind{observation.KindAbsent, observation.KindFile} {
			parent := AncestorState{
				Path:         "parent",
				ObservedFrom: ptr(t1),
				ObservedAt:   ptr(t1),
				Kind:         existingKind,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			}
			update := InventoryVersionUpdate{
				Expected:       invA,
				ManifestSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				Read:           PathRead{StorageID: id, Path: "parent/child", BeganAt: t2, EndedAt: t2},
				FoundBelow:     true,
				Ancestors:      []AncestorObservation{{Path: "parent", Record: ancestorDir(t0, t2)}},
			}
			pubs, err := update.SettleAncestors([]AncestorState{parent})
			if err != nil {
				t.Fatalf("kind %s: SettleAncestors err = %v", existingKind, err)
			}
			if len(pubs) != 1 || pubs[0].Record.Kind != observation.KindDirectory {
				t.Fatalf("kind %s: publications = %+v, want parent replaced with directory", existingKind, pubs)
			}
		}
	})

	t.Run("W3: delayed absence [T2, T2] disproved by child refresh begun at T3 > T2", func(t *testing.T) {
		parent := AncestorState{
			Path:         "parent",
			ObservedFrom: ptr(t2),
			ObservedAt:   ptr(t2),
			Kind:         observation.KindAbsent,
			Coverage:     observation.CoverageFull,
			Source:       ObservationSourceLive,
		}
		update := InventoryVersionUpdate{
			Expected:       invA,
			ManifestSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			Read:           PathRead{StorageID: id, Path: "parent/child", BeganAt: t3, EndedAt: t3},
			FoundBelow:     true,
			Ancestors:      []AncestorObservation{{Path: "parent", Record: ancestorDir(t0, t3)}},
		}
		pubs, err := update.SettleAncestors([]AncestorState{parent})
		if err != nil {
			t.Fatalf("SettleAncestors err = %v", err)
		}
		if len(pubs) != 1 || pubs[0].Record.Kind != observation.KindDirectory {
			t.Fatalf("publications = %+v, want delayed absence disproved", pubs)
		}
	})

	t.Run("W3: newer or simultaneous absence [T3, T3] not disproved by earlier child refresh begun at T2 <= T3", func(t *testing.T) {
		for _, childBegan := range []time.Time{t2, t3} {
			parent := AncestorState{
				Path:         "parent",
				ObservedFrom: ptr(t3),
				ObservedAt:   ptr(t3),
				Kind:         observation.KindAbsent,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			}
			update := InventoryVersionUpdate{
				Expected:       invA,
				ManifestSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				Read:           PathRead{StorageID: id, Path: "parent/child", BeganAt: childBegan, EndedAt: t3.Add(time.Minute)},
				FoundBelow:     true,
				Ancestors:      []AncestorObservation{{Path: "parent", Record: ancestorDir(t0, t3.Add(time.Minute))}},
			}
			pubs, err := update.SettleAncestors([]AncestorState{parent})
			if err != nil {
				t.Fatalf("childBegan %v: SettleAncestors err = %v", childBegan, err)
			}
			if len(pubs) != 0 {
				t.Fatalf("childBegan %v: publications = %+v, want newer absence kept", childBegan, pubs)
			}
		}
	})
}

func TestSettleInventoryPutInUseAndPathWindows(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	invID := extid.Payload{0x11}
	run := "1111111111111111111111111111111111111111111111111111111111111111"
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)
	t3 := t0.Add(3 * time.Minute)
	ptr := func(ts time.Time) *time.Time { return &ts }
	dir := ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &StatsRecord{Count: 2}}

	t.Run("older inventory put-in-use keeps newer live observation", func(t *testing.T) {
		read := PathRead{
			StorageID:   id,
			Path:        "data",
			Source:      ObservationSourceInventory,
			InventoryID: &invID,
			Run:         run,
			BeganAt:     t0,
			EndedAt:     t1,
			Captured:    map[string]bool{"data": true},
			Found:       map[string]ObservationRecord{"data": dir},
		}
		row := RegisteredPathState{
			Path:         "data",
			RegisteredAt: t0.Add(-time.Hour),
			ObservedFrom: ptr(t2),
			ObservedAt:   ptr(t2),
			Kind:         observation.KindDirectory,
			Coverage:     observation.CoverageFull,
			Source:       ObservationSourceLive,
		}
		settled, err := read.Settle([]RegisteredPathState{row})
		if err != nil {
			t.Fatal(err)
		}
		if settled.Result.UpdatedCount != 0 || settled.Result.UnchangedCount != 1 || settled.Result.Unchanged[0].Reason != UnchangedSuperseded {
			t.Fatalf("settled = %+v, want superseded", settled)
		}
	})

	t.Run("newer inventory put-in-use replaces older live observation", func(t *testing.T) {
		read := PathRead{
			StorageID:   id,
			Path:        "data",
			Source:      ObservationSourceInventory,
			InventoryID: &invID,
			Run:         run,
			BeganAt:     t2,
			EndedAt:     t3,
			Captured:    map[string]bool{"data": true},
			Found:       map[string]ObservationRecord{"data": dir},
		}
		row := RegisteredPathState{
			Path:         "data",
			RegisteredAt: t0.Add(-time.Hour),
			ObservedFrom: ptr(t1),
			ObservedAt:   ptr(t1),
			Kind:         observation.KindDirectory,
			Coverage:     observation.CoverageFull,
			Source:       ObservationSourceLive,
		}
		settled, err := read.Settle([]RegisteredPathState{row})
		if err != nil {
			t.Fatal(err)
		}
		if settled.Result.UpdatedCount != 1 || len(settled.Publications) != 1 {
			t.Fatalf("settled = %+v, want 1 update", settled)
		}
		pub := settled.Publications[0].Record
		if pub.ObservedFrom == nil || !pub.ObservedFrom.Equal(t2) || !pub.ObservedAt.Equal(t3) {
			t.Fatalf("published window = [%v, %v], want [%v, %v]", pub.ObservedFrom, pub.ObservedAt, t2, t3)
		}
	})

	t.Run("PathWindows overrides [BeganAt, EndedAt] for found and absent outcomes", func(t *testing.T) {
		read := PathRead{
			StorageID:   id,
			Path:        "data",
			Source:      ObservationSourceInventory,
			InventoryID: &invID,
			Run:         run,
			BeganAt:     t0,
			EndedAt:     t1,
			Captured:    map[string]bool{"data": true, "data/refreshed": true, "data/absent": true},
			Found:       map[string]ObservationRecord{"data": dir, "data/refreshed": dir},
			PathWindows: map[string]ObservationWindow{
				"data/refreshed": {From: ptr(t2), At: t3},
				"data/absent":    {From: ptr(t2), At: t3},
			},
		}
		rows := []RegisteredPathState{
			{Path: "data", RegisteredAt: t0.Add(-time.Hour), ObservedFrom: ptr(t1), ObservedAt: ptr(t1), Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			{Path: "data/refreshed", RegisteredAt: t0.Add(-time.Hour), ObservedFrom: ptr(t1), ObservedAt: ptr(t1), Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			{Path: "data/absent", RegisteredAt: t1},
		}
		settled, err := read.Settle(rows)
		if err != nil {
			t.Fatal(err)
		}
		if settled.Result.UpdatedCount != 2 || settled.Result.UnchangedCount != 1 || settled.Result.Unchanged[0] != (UnchangedPath{Path: "data", Reason: UnchangedSuperseded}) {
			t.Fatalf("settled = %+v, want data superseded and refreshed+absent updated", settled)
		}
		for _, pub := range settled.Publications {
			if pub.Record.ObservedFrom == nil || !pub.Record.ObservedFrom.Equal(t2) || !pub.Record.ObservedAt.Equal(t3) {
				t.Errorf("%s window = [%v, %v], want [%v, %v]", pub.Path, pub.Record.ObservedFrom, pub.Record.ObservedAt, t2, t3)
			}
		}
		if settled.Publications[1].Path != "data/absent" || settled.Publications[1].Record.Kind != observation.KindAbsent {
			t.Errorf("data/absent publication = %+v, want KindAbsent", settled.Publications[1])
		}
	})

	t.Run("undated inventory (zero BeganAt) cannot prove a path absent", func(t *testing.T) {
		read := PathRead{
			StorageID:   id,
			Path:        "data",
			Source:      ObservationSourceInventory,
			InventoryID: &invID,
			Run:         run,
			EndedAt:     t1,
			Captured:    map[string]bool{"data": true},
		}
		rows := []RegisteredPathState{{Path: "data", RegisteredAt: t0}}
		settled, err := read.Settle(rows)
		if err != nil {
			t.Fatal(err)
		}
		if settled.Result.UpdatedCount != 0 || settled.Result.UnchangedCount != 1 || settled.Result.Unchanged[0].Reason != UnchangedRegisteredLater {
			t.Fatalf("settled = %+v, want registered_later", settled)
		}
	})
}

func TestRegistrationObservationReplaces(t *testing.T) {
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)
	ptr := func(ts time.Time) *time.Time { return &ts }

	cases := []struct {
		name      string
		existing  ExistingObservation
		candidate CandidateObservation
		replace   bool
		want      bool
	}{
		{
			name:      "unobserved without replace",
			existing:  ExistingObservation{},
			candidate: CandidateObservation{ObservedFrom: ptr(t1), ObservedAt: t1, Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			replace:   false,
			want:      true,
		},
		{
			name:      "unobserved with replace",
			existing:  ExistingObservation{},
			candidate: CandidateObservation{ObservedFrom: ptr(t1), ObservedAt: t1, Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			replace:   true,
			want:      true,
		},
		{
			name:      "older existing without replace stays kept",
			existing:  ExistingObservation{ObservedFrom: ptr(t0), ObservedAt: ptr(t0), Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			candidate: CandidateObservation{ObservedFrom: ptr(t1), ObservedAt: t1, Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			replace:   false,
			want:      false,
		},
		{
			name:      "older existing with replace is replaced",
			existing:  ExistingObservation{ObservedFrom: ptr(t0), ObservedAt: ptr(t0), Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			candidate: CandidateObservation{ObservedFrom: ptr(t1), ObservedAt: t1, Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			replace:   true,
			want:      true,
		},
		{
			name:      "newer ObservedFrom existing with replace stays kept",
			existing:  ExistingObservation{ObservedFrom: ptr(t2), ObservedAt: ptr(t2), Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			candidate: CandidateObservation{ObservedFrom: ptr(t1), ObservedAt: t2.Add(time.Minute), Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			replace:   true,
			want:      false,
		},
		{
			name:      "exact tie with replace: live existing beats inventory candidate",
			existing:  ExistingObservation{ObservedFrom: ptr(t1), ObservedAt: ptr(t1), Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			candidate: CandidateObservation{ObservedFrom: ptr(t1), ObservedAt: t1, Coverage: observation.CoverageFull, Source: ObservationSourceInventory},
			replace:   true,
			want:      false,
		},
		{
			name:      "exact tie with replace: live candidate beats inventory existing",
			existing:  ExistingObservation{ObservedFrom: ptr(t1), ObservedAt: ptr(t1), Coverage: observation.CoverageFull, Source: ObservationSourceInventory},
			candidate: CandidateObservation{ObservedFrom: ptr(t1), ObservedAt: t1, Coverage: observation.CoverageFull, Source: ObservationSourceLive},
			replace:   true,
			want:      true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RegistrationObservationReplaces(tc.existing, tc.candidate, tc.replace); got != tc.want {
				t.Errorf("RegistrationObservationReplaces = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestObservationOfPopulatesObservedFrom(t *testing.T) {
	started := time.Date(2026, 12, 26, 10, 0, 0, 500, time.UTC)
	observed := started.Add(time.Minute)

	dated := ObservationOf(observation.Result{
		Kind:       observation.KindDirectory,
		Coverage:   observation.CoverageFull,
		StartedAt:  started,
		ObservedAt: observed,
	})
	if dated.ObservedFrom == nil || !dated.ObservedFrom.Equal(Instant(started)) {
		t.Fatalf("ObservedFrom = %v, want %v", dated.ObservedFrom, Instant(started))
	}

	undated := ObservationOf(observation.Result{
		Kind:       observation.KindDirectory,
		Coverage:   observation.CoverageFull,
		ObservedAt: observed,
	})
	if undated.ObservedFrom != nil {
		t.Fatalf("ObservedFrom = %v, want nil when StartedAt is zero", undated.ObservedFrom)
	}
}

// TestShouldReplaceObservationPermutationInvariance verifies that across
// distinct observation windows, coverages, and sources (without stateful
// WrittenInto restatement or FoundBelowAt overrides), folding a set of
// observations through ShouldReplaceObservation in every permutation always
// converges to the exact same winning (ObservedFrom, ObservedAt, Coverage,
// Source) metadata, and that CompareObservationWindow is a strict weak order.
func TestShouldReplaceObservationPermutationInvariance(t *testing.T) {
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	rng := rand.New(rand.NewPCG(0x5eed, 0xb00c))

	type item struct {
		from     *time.Time
		at       time.Time
		coverage observation.Coverage
		source   ObservationSource
	}
	sameKey := func(a, b item) bool {
		if a.coverage != b.coverage || a.source != b.source || !a.at.Equal(b.at) {
			return false
		}
		if a.from == nil || b.from == nil {
			return a.from == b.from
		}
		return a.from.Equal(*b.from)
	}
	drawItem := func() item {
		// Small discrete timestamp grid forces frequent overlaps, nested spans,
		// nil ObservedFrom (legacy rows), and exact window ties.
		endOff := time.Duration(rng.IntN(6)) * time.Second
		at := base.Add(endOff)
		var from *time.Time
		if rng.IntN(5) != 0 {
			startOff := time.Duration(rng.IntN(int(endOff/time.Second)+1)) * time.Second
			ts := base.Add(startOff)
			from = &ts
		}
		cov := observation.CoverageFull
		if rng.IntN(2) == 0 {
			cov = observation.CoverageTruncated
		}
		src := ObservationSourceLive
		if rng.IntN(2) == 0 {
			src = ObservationSourceInventory
		}
		return item{from: from, at: at, coverage: cov, source: src}
	}

	fold := func(order []item) item {
		cur := order[0]
		for _, next := range order[1:] {
			ex := ExistingObservation{
				ObservedFrom: cur.from,
				ObservedAt:   &cur.at,
				Coverage:     cur.coverage,
				Source:       cur.source,
			}
			cand := CandidateObservation{
				ObservedFrom: next.from,
				ObservedAt:   next.at,
				Coverage:     next.coverage,
				Source:       next.source,
			}
			if ShouldReplaceObservation(ex, cand, SettleOptions{}) {
				cur = next
			}
		}
		return cur
	}

	// Verify strict weak order axioms on CompareObservationWindow across 500 random triples.
	sign := func(c TimeComparison) int {
		switch c {
		case TimeEarlier:
			return -1
		case TimeEqual:
			return 0
		case TimeLater:
			return 1
		default:
			t.Fatalf("unexpected TimeComparison value %v", c)
			return 0
		}
	}
	for trial := range 500 {
		a, b, c := drawItem(), drawItem(), drawItem()
		wa := ObservationWindow{From: a.from, At: a.at}
		wb := ObservationWindow{From: b.from, At: b.at}
		wc := ObservationWindow{From: c.from, At: c.at}
		if CompareObservationWindow(wa, a.coverage, wa, a.coverage) != TimeEqual {
			t.Fatalf("trial %d: non-reflexive %+v", trial, wa)
		}
		ab := sign(CompareObservationWindow(wa, a.coverage, wb, b.coverage))
		ba := sign(CompareObservationWindow(wb, b.coverage, wa, a.coverage))
		if ab != -ba {
			t.Fatalf("trial %d: antisymmetry broken: cmp(a,b)=%d cmp(b,a)=%d", trial, ab, ba)
		}
		bc := sign(CompareObservationWindow(wb, b.coverage, wc, c.coverage))
		ac := sign(CompareObservationWindow(wa, a.coverage, wc, c.coverage))
		if ab >= 0 && bc >= 0 && ac < 0 {
			t.Fatalf("trial %d: transitivity broken: a>=b>=c but a<c", trial)
		}
		if ab > 0 && bc >= 0 && ac <= 0 {
			t.Fatalf("trial %d: strict transitivity broken: a>b>=c but a<=c", trial)
		}
	}

	// Generate all 24 permutations of 4 items across 500 trials (12,000 folds).
	var perms [][]int
	var genPerms func([]int, int)
	genPerms = func(a []int, k int) {
		if k == len(a) {
			cp := make([]int, len(a))
			copy(cp, a)
			perms = append(perms, cp)
			return
		}
		for i := k; i < len(a); i++ {
			a[k], a[i] = a[i], a[k]
			genPerms(a, k+1)
			a[k], a[i] = a[i], a[k]
		}
	}
	genPerms([]int{0, 1, 2, 3}, 0)

	for trial := range 500 {
		items := []item{drawItem(), drawItem(), drawItem(), drawItem()}
		want := fold(items)
		for _, perm := range perms[1:] {
			order := []item{items[perm[0]], items[perm[1]], items[perm[2]], items[perm[3]]}
			got := fold(order)
			if !sameKey(got, want) {
				t.Fatalf("trial %d: permutation %v converged to %+v, want %+v (items=%+v)", trial, perm, got, want, items)
			}
		}
	}
}

func TestShouldReplaceObservationStoreReport(t *testing.T) {
	stated := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	through := CurrentThrough(stated, true) // 2026-11-24T00:00:00Z
	beforeThrough := through.Add(-time.Hour)
	afterThrough := through.Add(time.Hour) // between through and stated

	cases := []struct {
		name      string
		existing  ExistingObservation
		candidate CandidateObservation
		opts      SettleOptions
		want      bool
	}{
		{
			name: "report_replaces_earlier_live",
			existing: ExistingObservation{
				ObservedFrom: &beforeThrough,
				ObservedAt:   &beforeThrough,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: &through,
				ObservedAt:   stated,
				FromReport:   true,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			want: true,
		},
		{
			name: "live_kept_over_report_on_exact_current_through_tie",
			existing: ExistingObservation{
				ObservedFrom: &through,
				ObservedAt:   &through,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: &through,
				ObservedAt:   stated,
				FromReport:   true,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			want: false,
		},
		{
			name: "report_does_not_replace_live_between_through_and_stated",
			existing: ExistingObservation{
				ObservedFrom: &afterThrough,
				ObservedAt:   &afterThrough,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: &through,
				ObservedAt:   stated,
				FromReport:   true,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			want: false,
		},
		{
			name: "report_with_stated_observed_from_clamped_to_current_through",
			existing: ExistingObservation{
				ObservedFrom: &afterThrough,
				ObservedAt:   &afterThrough,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			candidate: CandidateObservation{
				ObservedFrom: &stated,
				ObservedAt:   stated,
				FromReport:   true,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			want: false,
		},
		{
			name: "live_between_through_and_stated_replaces_existing_report",
			existing: ExistingObservation{
				ObservedFrom: &through,
				ObservedAt:   &stated,
				FromReport:   true,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			candidate: CandidateObservation{
				ObservedFrom: &afterThrough,
				ObservedAt:   afterThrough,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			want: true,
		},
		{
			name: "live_before_through_does_not_replace_existing_report",
			existing: ExistingObservation{
				ObservedFrom: &through,
				ObservedAt:   &stated,
				FromReport:   true,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			candidate: CandidateObservation{
				ObservedFrom: &beforeThrough,
				ObservedAt:   beforeThrough,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceLive,
			},
			want: false,
		},
		{
			name: "find_below_after_report_current_through_replaces_non_folder_report",
			existing: ExistingObservation{
				ObservedFrom: &through,
				ObservedAt:   &stated,
				FromReport:   true,
				Kind:         observation.KindObject,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			candidate: CandidateObservation{
				ObservedFrom: &beforeThrough,
				ObservedAt:   afterThrough,
				Kind:         observation.KindPrefix,
				Coverage:     observation.CoverageFull,
				Source:       ObservationSourceInventory,
			},
			opts: SettleOptions{FindBelowAt: &afterThrough},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShouldReplaceObservation(tc.existing, tc.candidate, tc.opts); got != tc.want {
				t.Errorf("ShouldReplaceObservation = %t, want %t", got, tc.want)
			}
		})
	}

	t.Run("report_PathWindows_caps_From_at_CurrentThrough_for_registered_later", func(t *testing.T) {
		bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}
		invID := extid.Payload{0x22}
		run := "2222222222222222222222222222222222222222222222222222222222222222"
		read := PathRead{
			StorageID:   bucket,
			Path:        "data/",
			Source:      ObservationSourceInventory,
			InventoryID: &invID,
			Run:         run,
			FromReport:  true,
			BeganAt:     stated,
			EndedAt:     stated,
			Captured:    map[string]bool{"data/": true, "data/new/": true},
			Found: map[string]ObservationRecord{
				"data/": {Kind: observation.KindPrefix, Coverage: observation.CoverageFull},
			},
			PathWindows: map[string]ObservationWindow{
				"data/":     {From: &stated, At: stated},
				"data/new/": {From: &stated, At: stated},
			},
		}
		rows := []RegisteredPathState{
			{Path: "data/", RegisteredAt: beforeThrough},
			{Path: "data/new/", RegisteredAt: afterThrough},
		}
		settled, err := read.Settle(rows)
		if err != nil {
			t.Fatalf("Settle: %v", err)
		}
		if len(settled.Publications) != 1 || settled.Publications[0].Path != "data/" {
			t.Fatalf("Publications = %+v, want only data/", settled.Publications)
		}
		if got := settled.Publications[0].Record.ObservedFrom; got == nil || !got.Equal(through) {
			t.Fatalf("data/ ObservedFrom = %v, want %v", got, through)
		}
		if len(settled.Result.Unchanged) != 1 || settled.Result.Unchanged[0].Path != "data/new/" || settled.Result.Unchanged[0].Reason != UnchangedRegisteredLater {
			t.Fatalf("Unchanged = %+v, want data/new/ registered_later", settled.Result.Unchanged)
		}
	})
}
