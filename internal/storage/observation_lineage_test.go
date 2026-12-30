// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestNewObservationLineage(t *testing.T) {
	invID := extid.Payload{1, 2, 3}
	m1 := strings.Repeat("a", 64)
	m2 := strings.Repeat("b", 64)

	for _, test := range []struct {
		name            string
		lineage         storage.ObservationLineage
		wantActive      bool
		wantID          extid.Payload
		wantManifest    string
		wantLineage     string
		wantMaterialize bool
	}{
		{
			name:    "zero value is inactive",
			lineage: storage.ObservationLineage{},
		},
		{
			name:    "empty manifest returns inactive",
			lineage: storage.NewObservationLineage(invID, "", m1),
		},
		{
			name:            "empty lineage defaults to manifest",
			lineage:         storage.NewObservationLineage(invID, m1, ""),
			wantActive:      true,
			wantID:          invID,
			wantManifest:    m1,
			wantLineage:     m1,
			wantMaterialize: false,
		},
		{
			name:            "equal manifest and lineage does not need materialize",
			lineage:         storage.NewObservationLineage(invID, m1, m1),
			wantActive:      true,
			wantID:          invID,
			wantManifest:    m1,
			wantLineage:     m1,
			wantMaterialize: false,
		},
		{
			name:            "distinct lineage needs materialize",
			lineage:         storage.NewObservationLineage(invID, m2, m1),
			wantActive:      true,
			wantID:          invID,
			wantManifest:    m2,
			wantLineage:     m1,
			wantMaterialize: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.lineage.Active(); got != test.wantActive {
				t.Errorf("Active() = %v, want %v", got, test.wantActive)
			}
			if got := test.lineage.InventoryID(); got != test.wantID {
				t.Errorf("InventoryID() = %v, want %v", got, test.wantID)
			}
			if got := test.lineage.Manifest(); got != test.wantManifest {
				t.Errorf("Manifest() = %q, want %q", got, test.wantManifest)
			}
			if got := test.lineage.Lineage(); got != test.wantLineage {
				t.Errorf("Lineage() = %q, want %q", got, test.wantLineage)
			}
			if got := test.lineage.NeedsMaterialize(); got != test.wantMaterialize {
				t.Errorf("NeedsMaterialize() = %v, want %v", got, test.wantMaterialize)
			}
		})
	}
}

func TestObservationLineageReadStamp(t *testing.T) {
	invA := extid.Payload{1}
	invB := extid.Payload{2}
	m1 := strings.Repeat("1", 64)
	m2 := strings.Repeat("2", 64)
	m3 := strings.Repeat("3", 64)

	active := storage.NewObservationLineage(invA, m2, m1)
	inactive := storage.ObservationLineage{}

	for _, test := range []struct {
		name    string
		lineage storage.ObservationLineage
		invID   *extid.Payload
		stamp   string
		want    string
	}{
		{"inactive passes through", inactive, &invA, m1, m1},
		{"nil inventory passes through", active, nil, m1, m1},
		{"other inventory passes through", active, &invB, m1, m1},
		{"active lineage translates to current manifest", active, &invA, m1, m2},
		{"current manifest stays unchanged", active, &invA, m2, m2},
		{"historical manifest passes through", active, &invA, m3, m3},
		{"empty stamp passes through", active, &invA, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.lineage.ReadStamp(test.invID, test.stamp); got != test.want {
				t.Errorf("ReadStamp = %q, want %q", got, test.want)
			}
		})
	}
}

func TestObservationLineageTranslateObservation(t *testing.T) {
	invA := extid.Payload{1}
	invB := extid.Payload{2}
	m1 := strings.Repeat("1", 64)
	m2 := strings.Repeat("2", 64)
	m3 := strings.Repeat("3", 64)

	active := storage.NewObservationLineage(invA, m2, m1)

	// Nil record and inactive lineage are no-ops.
	active.TranslateObservation(nil)
	inactiveRec := storage.ObservationRecord{
		Source:      storage.ObservationSourceInventory,
		InventoryID: &invA,
		Run:         m1,
	}
	(storage.ObservationLineage{}).TranslateObservation(&inactiveRec)
	if inactiveRec.Run != m1 {
		t.Fatalf("inactive TranslateObservation mutated Run to %q, want %q", inactiveRec.Run, m1)
	}

	for _, test := range []struct {
		name        string
		record      storage.ObservationRecord
		wantRun     string
		wantWritten string
	}{
		{
			name: "inventory observation translates Run",
			record: storage.ObservationRecord{
				Source:      storage.ObservationSourceInventory,
				InventoryID: &invA,
				Run:         m1,
			},
			wantRun: m2,
		},
		{
			name: "live observation does not translate Run but translates WrittenInto",
			record: storage.ObservationRecord{
				Source:      storage.ObservationSourceLive,
				InventoryID: &invA,
				Run:         m1,
				WrittenInto: &storage.InventoryVersion{InventoryID: invA, ManifestSHA256: m1},
			},
			wantRun:     m1,
			wantWritten: m2,
		},
		{
			name: "unrelated inventory passes through",
			record: storage.ObservationRecord{
				Source:      storage.ObservationSourceInventory,
				InventoryID: &invB,
				Run:         m1,
				WrittenInto: &storage.InventoryVersion{InventoryID: invB, ManifestSHA256: m1},
			},
			wantRun:     m1,
			wantWritten: m1,
		},
		{
			name: "historical manifest passes through",
			record: storage.ObservationRecord{
				Source:      storage.ObservationSourceInventory,
				InventoryID: &invA,
				Run:         m3,
				WrittenInto: &storage.InventoryVersion{InventoryID: invA, ManifestSHA256: m3},
			},
			wantRun:     m3,
			wantWritten: m3,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			rec := test.record
			active.TranslateObservation(&rec)
			if rec.Run != test.wantRun {
				t.Errorf("Run = %q, want %q", rec.Run, test.wantRun)
			}
			gotWritten := ""
			if rec.WrittenInto != nil {
				gotWritten = rec.WrittenInto.ManifestSHA256
			}
			if gotWritten != test.wantWritten {
				t.Errorf("WrittenInto.ManifestSHA256 = %q, want %q", gotWritten, test.wantWritten)
			}
		})
	}
}

func TestObservationLineageWriteStamp(t *testing.T) {
	invA := extid.Payload{1}
	invB := extid.Payload{2}
	m1 := strings.Repeat("1", 64)
	m2 := strings.Repeat("2", 64)
	m3 := strings.Repeat("3", 64)

	carried := storage.NewObservationLineage(invA, m2, m1)
	same := storage.NewObservationLineage(invA, m1, m1)
	inactive := storage.ObservationLineage{}

	for _, test := range []struct {
		name     string
		lineage  storage.ObservationLineage
		invID    *extid.Payload
		manifest string
		want     string
		wantErr  error
	}{
		{"inactive passes through", inactive, &invA, m1, m1, nil},
		{"nil inventory passes through", carried, nil, m1, m1, nil},
		{"other inventory passes through", carried, &invB, m1, m1, nil},
		{"current manifest maps to lineage", carried, &invA, m2, m1, nil},
		{"unshifted current manifest maps to itself", same, &invA, m1, m1, nil},
		{"anti-spoofing refuses replaced manifest colliding with carried lineage", carried, &invA, m1, "", storage.ErrInventoryVersionChanged},
		{"unrelated historical manifest passes through", carried, &invA, m3, m3, nil},
		{"empty manifest passes through", carried, &invA, "", "", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := test.lineage.WriteStamp(test.invID, test.manifest)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("WriteStamp err = %v, want %v", err, test.wantErr)
			}
			if got != test.want {
				t.Errorf("WriteStamp = %q, want %q", got, test.want)
			}
		})
	}
}

func TestObservationLineageTranslateWriteObservation(t *testing.T) {
	invA := extid.Payload{1}
	invB := extid.Payload{2}
	m1 := strings.Repeat("1", 64)
	m2 := strings.Repeat("2", 64)
	m3 := strings.Repeat("3", 64)

	carried := storage.NewObservationLineage(invA, m2, m1)

	// Nil record and inactive lineage succeed without changes.
	if err := carried.TranslateWriteObservation(nil); err != nil {
		t.Fatalf("TranslateWriteObservation(nil) = %v, want nil", err)
	}
	inactiveRec := storage.ObservationRecord{
		Source:      storage.ObservationSourceInventory,
		InventoryID: &invA,
		Run:         m2,
	}
	if err := (storage.ObservationLineage{}).TranslateWriteObservation(&inactiveRec); err != nil || inactiveRec.Run != m2 {
		t.Fatalf("inactive TranslateWriteObservation = (%q, %v), want (%q, nil)", inactiveRec.Run, err, m2)
	}

	// Aliasing check: translating WrittenInto must not mutate the original pointer.
	origWritten := &storage.InventoryVersion{InventoryID: invA, ManifestSHA256: m2}
	aliased := storage.ObservationRecord{
		Source:      storage.ObservationSourceLive,
		WrittenInto: origWritten,
	}
	if err := carried.TranslateWriteObservation(&aliased); err != nil {
		t.Fatalf("TranslateWriteObservation(aliased) = %v, want nil", err)
	}
	if aliased.WrittenInto.ManifestSHA256 != m1 {
		t.Errorf("aliased WrittenInto.ManifestSHA256 = %q, want %q", aliased.WrittenInto.ManifestSHA256, m1)
	}
	if origWritten.ManifestSHA256 != m2 {
		t.Errorf("original WrittenInto pointer mutated to %q, want %q", origWritten.ManifestSHA256, m2)
	}

	for _, test := range []struct {
		name        string
		record      storage.ObservationRecord
		wantRun     string
		wantWritten string
		wantErr     error
	}{
		{
			name: "inventory current manifest maps to lineage",
			record: storage.ObservationRecord{
				Source:      storage.ObservationSourceInventory,
				InventoryID: &invA,
				Run:         m2,
			},
			wantRun: m1,
		},
		{
			name: "live observation maps WrittenInto current manifest to lineage",
			record: storage.ObservationRecord{
				Source:      storage.ObservationSourceLive,
				InventoryID: &invA,
				Run:         m1,
				WrittenInto: &storage.InventoryVersion{InventoryID: invA, ManifestSHA256: m2},
			},
			wantRun:     m1,
			wantWritten: m1,
		},
		{
			name: "anti-spoofing refuses inventory Run colliding with carried lineage",
			record: storage.ObservationRecord{
				Source:      storage.ObservationSourceInventory,
				InventoryID: &invA,
				Run:         m1,
			},
			wantRun: m1,
			wantErr: storage.ErrInventoryVersionChanged,
		},
		{
			name: "anti-spoofing refuses WrittenInto colliding with carried lineage without mutating Run",
			record: storage.ObservationRecord{
				Source:      storage.ObservationSourceInventory,
				InventoryID: &invA,
				Run:         m2,
				WrittenInto: &storage.InventoryVersion{InventoryID: invA, ManifestSHA256: m1},
			},
			wantRun:     m2,
			wantWritten: m1,
			wantErr:     storage.ErrInventoryVersionChanged,
		},
		{
			name: "unrelated inventory and historical manifests pass through",
			record: storage.ObservationRecord{
				Source:      storage.ObservationSourceInventory,
				InventoryID: &invB,
				Run:         m1,
				WrittenInto: &storage.InventoryVersion{InventoryID: invA, ManifestSHA256: m3},
			},
			wantRun:     m1,
			wantWritten: m3,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			rec := test.record
			err := carried.TranslateWriteObservation(&rec)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("TranslateWriteObservation err = %v, want %v", err, test.wantErr)
			}
			if rec.Run != test.wantRun {
				t.Errorf("Run = %q, want %q", rec.Run, test.wantRun)
			}
			gotWritten := ""
			if rec.WrittenInto != nil {
				gotWritten = rec.WrittenInto.ManifestSHA256
			}
			if gotWritten != test.wantWritten {
				t.Errorf("WrittenInto.ManifestSHA256 = %q, want %q", gotWritten, test.wantWritten)
			}
		})
	}
}

func TestPlanLineageUpdate(t *testing.T) {
	invA := extid.Payload{1}
	invB := extid.Payload{2}
	fsID := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{9}}}
	bkID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{8}}}
	m1 := strings.Repeat("1", 64)
	m2 := strings.Repeat("2", 64)
	m3 := strings.Repeat("3", 64)

	makeUpdate := func(storageID extid.StorageID, path string, expectedManifest, newManifest string, keepsOthers, replacedHolder bool) storage.InventoryVersionUpdate {
		return storage.InventoryVersionUpdate{
			Expected:       storage.InventoryVersion{InventoryID: invA, ManifestSHA256: expectedManifest},
			ManifestSHA256: newManifest,
			Read:           storage.PathRead{StorageID: storageID, Path: path},
			KeepsOthers:    keepsOthers,
			ReplacedHolder: replacedHolder,
		}
	}

	for _, test := range []struct {
		name           string
		current        storage.ObservationLineage
		update         storage.InventoryVersionUpdate
		unupdatedCount int
		wantAction     storage.LineageAction
		wantTarget     string
	}{
		{
			name:           "non-carrying update materializes to new manifest",
			current:        storage.NewObservationLineage(invA, m2, m1),
			update:         makeUpdate(fsID, "a/b", m2, m3, false, false),
			unupdatedCount: 0,
			wantAction:     storage.LineageMaterialize,
			wantTarget:     m3,
		},
		{
			name:           "root replace materializes to new manifest",
			current:        storage.NewObservationLineage(invA, m2, m1),
			update:         makeUpdate(fsID, "", m2, m3, true, false),
			unupdatedCount: 0,
			wantAction:     storage.LineageMaterialize,
			wantTarget:     m3,
		},
		{
			name:           "top-level path with ReplacedHolder resolves ReplacedPath to root and materializes",
			current:        storage.NewObservationLineage(invA, m2, m1),
			update:         makeUpdate(fsID, "top", m2, m3, true, true),
			unupdatedCount: 0,
			wantAction:     storage.LineageMaterialize,
			wantTarget:     m3,
		},
		{
			name:           "inactive current lineage materializes to new manifest",
			current:        storage.ObservationLineage{},
			update:         makeUpdate(fsID, "a/b", m1, m2, true, false),
			unupdatedCount: 0,
			wantAction:     storage.LineageMaterialize,
			wantTarget:     m2,
		},
		{
			name:           "different inventory materializes to new manifest",
			current:        storage.NewObservationLineage(invB, m1, m1),
			update:         makeUpdate(fsID, "a/b", m1, m2, true, false),
			unupdatedCount: 0,
			wantAction:     storage.LineageMaterialize,
			wantTarget:     m2,
		},
		{
			name:           "carrying with zero unupdated carries lineage on hop 1",
			current:        storage.NewObservationLineage(invA, m1, m1),
			update:         makeUpdate(fsID, "a/b", m1, m2, true, false),
			unupdatedCount: 0,
			wantAction:     storage.LineageCarry,
			wantTarget:     m1,
		},
		{
			name:           "carrying with zero unupdated carries lineage on hop 2+",
			current:        storage.NewObservationLineage(invA, m2, m1),
			update:         makeUpdate(bkID, "a/b/", m2, m3, true, false),
			unupdatedCount: 0,
			wantAction:     storage.LineageCarry,
			wantTarget:     m1,
		},
		{
			name:           "carrying with unupdated on hop 1 rebases outside replaced",
			current:        storage.NewObservationLineage(invA, m1, m1),
			update:         makeUpdate(fsID, "a/b", m1, m2, true, false),
			unupdatedCount: 2,
			wantAction:     storage.LineageRebaseOutside,
			wantTarget:     m2,
		},
		{
			name:           "carrying with unupdated on hop 2+ pins unupdated and keeps lineage",
			current:        storage.NewObservationLineage(invA, m2, m1),
			update:         makeUpdate(fsID, "a/b", m2, m3, true, false),
			unupdatedCount: 3,
			wantAction:     storage.LineagePinUnupdated,
			wantTarget:     m1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			gotAction, gotTarget := storage.PlanLineageUpdate(test.current, test.update, test.unupdatedCount)
			if gotAction != test.wantAction || gotTarget != test.wantTarget {
				t.Errorf("PlanLineageUpdate = (%v, %q), want (%v, %q)", gotAction, gotTarget, test.wantAction, test.wantTarget)
			}
		})
	}
}

func TestEncodeDecodeObservationProvenance(t *testing.T) {
	inv := extid.Payload{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	stamp := strings.Repeat("a", 64)

	for _, tc := range []struct {
		name string
		obs  storage.ObservationRecord
	}{
		{
			name: "inventory with id and run",
			obs:  storage.ObservationRecord{Source: storage.ObservationSourceInventory, InventoryID: &inv, Run: stamp},
		},
		{
			name: "inventory with nil id and run",
			obs:  storage.ObservationRecord{Source: storage.ObservationSourceInventory, Run: stamp},
		},
		{
			name: "live without written into",
			obs:  storage.ObservationRecord{Source: storage.ObservationSourceLive},
		},
		{
			name: "live with written into",
			obs: storage.ObservationRecord{
				Source:      storage.ObservationSourceLive,
				WrittenInto: &storage.InventoryVersion{InventoryID: inv, ManifestSHA256: stamp},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enc := storage.EncodeObservationProvenance(tc.obs)
			var got storage.ObservationRecord
			if err := storage.DecodeObservationProvenance(&got, tc.obs.Source, enc.InventoryID, enc.VersionStamp); err != nil {
				t.Fatalf("DecodeObservationProvenance: %v", err)
			}
			if got.Source != tc.obs.Source || got.Run != tc.obs.Run {
				t.Fatalf("decoded = %+v, want %+v", got, tc.obs)
			}
			if (got.InventoryID == nil) != (tc.obs.InventoryID == nil) || (got.InventoryID != nil && *got.InventoryID != *tc.obs.InventoryID) {
				t.Fatalf("InventoryID = %v, want %v", got.InventoryID, tc.obs.InventoryID)
			}
			if (got.WrittenInto == nil) != (tc.obs.WrittenInto == nil) || (got.WrittenInto != nil && *got.WrittenInto != *tc.obs.WrittenInto) {
				t.Fatalf("WrittenInto = %+v, want %+v", got.WrittenInto, tc.obs.WrittenInto)
			}
		})
	}

	var bad storage.ObservationRecord
	if err := storage.DecodeObservationProvenance(&bad, storage.ObservationSourceInventory, &inv, "short"); err == nil {
		t.Error("expected error for short inventory run stamp")
	}
	if err := storage.DecodeObservationProvenance(&bad, storage.ObservationSourceLive, &inv, ""); err == nil {
		t.Error("expected error for partial live inventory version")
	}
	if err := storage.DecodeObservationProvenance(&bad, storage.ObservationSource("bogus"), nil, ""); err == nil {
		t.Error("expected error for unknown observation source")
	}
}
