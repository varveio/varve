// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// keptVersion is a new version, at manifest b…, of the inventory at
// manifest a… that completeStamp's figures were counted for, which
// replaced the keys of logs/2026/ alone and counted them.
func keptVersion() storage.InventoryVersionUpdate {
	return storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: extid.Payload{1}, ManifestSHA256: strings.Repeat("a", 64)},
		ManifestSHA256: strings.Repeat("b", 64),
		Read:           storage.PathRead{StorageID: extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{9}}}, Path: "logs/2026/"},
		KeepsOthers:    true,
		Figures: &storage.VersionFigures{
			Prefix:         "logs/2026/",
			InventoryID:    extid.Payload{1},
			ManifestSHA256: strings.Repeat("b", 64),
			Coverage:       storage.InventoryCoverageFull,
		},
	}
}

// TestInventoryVersionUpdateFiguresAction states what a new version does
// to the stored totals: every figure goes where the version reads the
// other paths otherwise; the stored totals are kept where they are
// complete, were counted for the version replaced, and the update counted
// the very range it replaced for both versions; otherwise the figures
// that hold the replaced range go. No operation sends the root's range: a
// refresh of the root makes a new listing, which clears every figure once
// it is put in use.
func TestInventoryVersionUpdateFiguresAction(t *testing.T) {
	c := strings.Repeat("c", 64)
	tests := []struct {
		name   string
		update func(*storage.InventoryVersionUpdate)
		stamp  func(*storage.FiguresStamp)
		want   storage.VersionFiguresAction
	}{
		{"counted for the version replaced", func(*storage.InventoryVersionUpdate) {}, func(*storage.FiguresStamp) {}, storage.VersionKeepsFigures},
		{"the root's range counted", func(u *storage.InventoryVersionUpdate) { u.Read.Path, u.Figures.Prefix = "", "" }, func(*storage.FiguresStamp) {}, storage.VersionKeepsFigures},

		// Other paths read otherwise: nothing of the version replaced is
		// the new one's, whatever else holds.
		{"reads other paths otherwise", func(u *storage.InventoryVersionUpdate) { u.KeepsOthers = false }, func(*storage.FiguresStamp) {}, storage.VersionClearsAllFigures},
		{"reads other paths otherwise, nothing counted", func(u *storage.InventoryVersionUpdate) { u.KeepsOthers, u.Figures = false, nil }, func(*storage.FiguresStamp) {}, storage.VersionClearsAllFigures},
		{"reads other paths otherwise, figures not complete", func(u *storage.InventoryVersionUpdate) { u.KeepsOthers = false }, func(s *storage.FiguresStamp) { s.Generation = 8 }, storage.VersionClearsAllFigures},

		// The update cannot keep the figures exact.
		{"nothing counted", func(u *storage.InventoryVersionUpdate) { u.Figures = nil }, func(*storage.FiguresStamp) {}, storage.VersionClearsReplacedRange},
		{"listed the folder holding the path again", func(u *storage.InventoryVersionUpdate) { u.ReplacedHolder = true }, func(*storage.FiguresStamp) {}, storage.VersionClearsReplacedRange},
		{"listed the folder holding the path again, and counted it", func(u *storage.InventoryVersionUpdate) { u.ReplacedHolder, u.Figures.Prefix = true, "logs/" }, func(*storage.FiguresStamp) {}, storage.VersionClearsReplacedRange},
		{"counted another range", func(u *storage.InventoryVersionUpdate) { u.Figures.Prefix = "logs/" }, func(*storage.FiguresStamp) {}, storage.VersionClearsReplacedRange},
		{"counted for another new manifest", func(u *storage.InventoryVersionUpdate) { u.Figures.ManifestSHA256 = c }, func(*storage.FiguresStamp) {}, storage.VersionClearsReplacedRange},
		{"counted another inventory", func(u *storage.InventoryVersionUpdate) { u.Figures.InventoryID = extid.Payload{2} }, func(*storage.FiguresStamp) {}, storage.VersionClearsReplacedRange},
		{"counted the inventory in use, but expected another", func(u *storage.InventoryVersionUpdate) { u.Expected.InventoryID = extid.Payload{2} }, func(*storage.FiguresStamp) {}, storage.VersionClearsReplacedRange},
		{"counted at another coverage", func(u *storage.InventoryVersionUpdate) { u.Figures.Coverage = storage.InventoryCoverageTruncated }, func(*storage.FiguresStamp) {}, storage.VersionClearsReplacedRange},

		// The stored totals are not those of the version replaced.
		{"figures not complete", func(*storage.InventoryVersionUpdate) {}, func(s *storage.FiguresStamp) { s.Generation = 8 }, storage.VersionClearsReplacedRange},
		{"no figures stored", func(*storage.InventoryVersionUpdate) {}, func(s *storage.FiguresStamp) { s.FiguresManifestSHA256, s.FiguresGeneration = "", nil }, storage.VersionClearsReplacedRange},
		{"no inventory in use", func(*storage.InventoryVersionUpdate) {}, func(s *storage.FiguresStamp) { s.InventoryID = nil }, storage.VersionClearsReplacedRange},
		{"complete at another manifest than the version replaced", func(*storage.InventoryVersionUpdate) {}, func(s *storage.FiguresStamp) {
			s.InventoryManifestSHA256, s.HandleManifestSHA256, s.FiguresManifestSHA256, s.ProfilesManifestSHA256 = c, c, c, c
		}, storage.VersionClearsReplacedRange},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			update := keptVersion()
			test.update(&update)
			stamp := completeStamp()
			test.stamp(&stamp)
			if got := update.FiguresAction(stamp); got != test.want {
				t.Errorf("FiguresAction() = %d, want %d", got, test.want)
			}
		})
	}

	var zero storage.VersionFiguresAction
	if zero != storage.VersionClearsAllFigures {
		t.Errorf("the zero VersionFiguresAction is %d, want VersionClearsAllFigures", zero)
	}
}
