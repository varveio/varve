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

var (
	stampInventory = extid.Payload{1}
	otherInventory = extid.Payload{2}
	stampManifest  = strings.Repeat("a", 64)
	otherManifest  = strings.Repeat("b", 64)
)

// completeStamp is a stamp of figures counted for the inventory in use at
// its handle's manifest and for the paths registered now, at generation 7.
func completeStamp() storage.FiguresStamp {
	return storage.FiguresStamp{
		Generation:              7,
		InventoryID:             new(stampInventory),
		InventoryManifestSHA256: stampManifest,
		Coverage:                storage.InventoryCoverageFull,
		HandleManifestSHA256:    stampManifest,
		FiguresManifestSHA256:   stampManifest,
		FiguresGeneration:       new(int64(7)),
		ProfilesManifestSHA256:  stampManifest,
	}
}

// TestFiguresStamp states what each state of the stamp means for the
// stored totals, asked of the version 1 at a… with full coverage and at
// registration generation 7:
//
//   - complete: readers take the stored totals as present only when every
//     manifest is the handle's and the generation is the storage's;
//   - served: a stored profile is served from the version the handle
//     names, complete or not, while there is one;
//   - counted: a write that keeps the figures exact needs them stamped for
//     the version and coverage it read, whatever the handle or the
//     generation now;
//   - refused: a publication is refused where the version it counted is
//     not in use, the inventory in use at its row's and its handle's
//     manifest (InUse), and else where the generation moved; what the
//     figures were counted for before does not matter.
func TestFiguresStamp(t *testing.T) {
	a, b := stampManifest, otherManifest
	asked := storage.InventoryVersion{InventoryID: stampInventory, ManifestSHA256: a}
	tests := []struct {
		name     string
		change   func(*storage.FiguresStamp)
		asked    *storage.InventoryVersion // asked's otherwise
		complete bool
		served   string // the manifest HandleVersion names, "" for none
		counted  bool
		refused  storage.FiguresChange
	}{
		{name: "every manifest and the generation agree", change: func(*storage.FiguresStamp) {}, complete: true, served: a, counted: true},
		{name: "truncated coverage", change: func(s *storage.FiguresStamp) { s.Coverage = storage.InventoryCoverageTruncated }, complete: true, served: a},
		{name: "generation 0 stamped 0", change: func(s *storage.FiguresStamp) { s.Generation, s.FiguresGeneration = 0, new(int64(0)) }, complete: true, served: a, counted: true, refused: storage.FiguresRegistrationsChanged},

		// The inventory in use or its version moved.
		{name: "no inventory in use", change: func(s *storage.FiguresStamp) { s.InventoryID = nil }, refused: storage.FiguresInventoryChanged},
		{name: "another inventory in use", change: func(s *storage.FiguresStamp) { s.InventoryID = new(otherInventory) }, complete: true, served: a, refused: storage.FiguresInventoryChanged},
		{name: "another inventory in use, and a registration", change: func(s *storage.FiguresStamp) { s.InventoryID, s.Generation = new(otherInventory), 8 }, served: a, refused: storage.FiguresInventoryChanged},
		{name: "handle at a new manifest", change: func(s *storage.FiguresStamp) { s.HandleManifestSHA256 = b }, served: b, counted: true, refused: storage.FiguresInventoryChanged},
		{name: "handle without manifest", change: func(s *storage.FiguresStamp) { s.HandleManifestSHA256 = "" }, counted: true, refused: storage.FiguresInventoryChanged},
		{name: "inventory row at another manifest", change: func(s *storage.FiguresStamp) { s.InventoryManifestSHA256 = b }, served: a, counted: true, refused: storage.FiguresInventoryChanged},
		{name: "inventory row without manifest", change: func(s *storage.FiguresStamp) { s.InventoryManifestSHA256 = "" }, served: a, counted: true, refused: storage.FiguresInventoryChanged},

		// What the figures were counted for moved.
		{name: "figures counted at another manifest", change: func(s *storage.FiguresStamp) { s.FiguresManifestSHA256 = b }, served: a},
		{name: "figures not stamped", change: func(s *storage.FiguresStamp) { s.FiguresManifestSHA256, s.FiguresGeneration = "", nil }, served: a},
		{name: "figures and profiles cleared", change: func(s *storage.FiguresStamp) {
			s.FiguresManifestSHA256, s.FiguresGeneration, s.ProfilesManifestSHA256 = "", nil, ""
		}, served: a},
		{name: "figures generation ahead", change: func(s *storage.FiguresStamp) { s.FiguresGeneration = new(int64(8)) }, served: a, counted: true},
		{name: "figures generation missing", change: func(s *storage.FiguresStamp) { s.FiguresGeneration = nil }, served: a, counted: true},
		{name: "generation 0 not stamped", change: func(s *storage.FiguresStamp) { s.Generation, s.FiguresGeneration = 0, nil }, served: a, counted: true, refused: storage.FiguresRegistrationsChanged},
		{name: "profiles at another manifest", change: func(s *storage.FiguresStamp) { s.ProfilesManifestSHA256 = b }, served: a, counted: true},
		{name: "profiles cleared", change: func(s *storage.FiguresStamp) { s.ProfilesManifestSHA256 = "" }, served: a, counted: true},

		// The registered paths moved.
		{name: "a registration since the count", change: func(s *storage.FiguresStamp) { s.Generation = 8 }, served: a, counted: true, refused: storage.FiguresRegistrationsChanged},
		{name: "generation behind the count", change: func(s *storage.FiguresStamp) { s.Generation = 5 }, served: a, counted: true, refused: storage.FiguresRegistrationsChanged},

		// A manifest that is not recorded matches nothing, not even a
		// version asked for with none.
		{name: "no manifest anywhere", change: func(s *storage.FiguresStamp) {
			s.HandleManifestSHA256, s.InventoryManifestSHA256, s.FiguresManifestSHA256, s.ProfilesManifestSHA256 = "", "", "", ""
		}, refused: storage.FiguresInventoryChanged},
		{name: "no manifest anywhere, none asked", change: func(s *storage.FiguresStamp) {
			s.HandleManifestSHA256, s.InventoryManifestSHA256, s.FiguresManifestSHA256, s.ProfilesManifestSHA256 = "", "", "", ""
		}, asked: &storage.InventoryVersion{InventoryID: stampInventory}, refused: storage.FiguresInventoryChanged},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stamp := completeStamp()
			test.change(&stamp)
			version := asked
			if test.asked != nil {
				version = *test.asked
			}

			if got := stamp.Complete(); got != test.complete {
				t.Errorf("Complete() = %v, want %v", got, test.complete)
			}
			served, ok := stamp.HandleVersion()
			switch {
			case test.served == "" && ok:
				t.Errorf("HandleVersion() = %+v, want none", served)
			case test.served != "" && (!ok || served != storage.InventoryVersion{InventoryID: *stamp.InventoryID, ManifestSHA256: test.served}):
				t.Errorf("HandleVersion() = %+v, %v, want the inventory in use at %.1s…", served, ok, test.served)
			}
			if got := stamp.CountedFor(version, storage.InventoryCoverageFull); got != test.counted {
				t.Errorf("CountedFor() = %v, want %v", got, test.counted)
			}

			// A publication is refused for the inventory exactly where the
			// version is not in use, as a refresh's is.
			if got := stamp.InUse(version); got != (test.refused != storage.FiguresInventoryChanged) {
				t.Errorf("InUse() = %v, want %v", got, !got)
			}
			err := stamp.CheckPublication(version, 7)
			if test.refused == "" {
				if err != nil {
					t.Errorf("CheckPublication() = %v, want nil", err)
				}
				return
			}
			var changed *storage.FiguresChangedError
			if !errors.As(err, &changed) || changed.Change != test.refused {
				t.Fatalf("CheckPublication() = %v, want a refusal of %q", err, test.refused)
			}
			// The refusal names the inventory in use, nil for none.
			if (changed.Current == nil) != (stamp.InventoryID == nil) || changed.Current != nil && *changed.Current != *stamp.InventoryID {
				t.Errorf("Current = %v, want %v", changed.Current, stamp.InventoryID)
			}
		})
	}
}
