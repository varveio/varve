// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

// VersionFiguresAction is what publishing a new version of a storage's
// inventory in use does to its stored totals and profiles
// (InventoryVersionUpdate.FiguresAction). A store carries out the one it
// is given in the transaction that publishes the version; the order of its
// writes is the store's. The zero value clears every figure.
type VersionFiguresAction uint8

const (
	// VersionClearsAllFigures clears every stored total, class row and
	// profile of the storage, and the handle's stamp: the version does
	// not read the paths beside the range it replaced as the version
	// replaced did (KeepsOthers), so no figure of that version is the new
	// one's.
	VersionClearsAllFigures VersionFiguresAction = iota

	// VersionClearsReplacedRange clears the own totals, class rows and
	// profiles of the registered paths at, under and above ReplacedPath,
	// whose figures hold keys of the range replaced, carries the profiles
	// left to the new manifest, only from the version replaced (otherwise
	// it deletes them all), and clears the handle's stamp: the stored
	// totals are no longer all there.
	VersionClearsReplacedRange

	// VersionKeepsFigures keeps the stored totals complete with what the
	// update counted of the range (VersionFigures), where the store finds
	// the record as the count found it; where it does not, the store
	// writes nothing for it and carries out VersionClearsReplacedRange
	// instead.
	VersionKeepsFigures
)

// FiguresAction decides what publishing update does to the stored totals,
// stamped as before in the publishing transaction. It keeps them only
// where update counted the range it replaced (Figures) for that range, for
// the version replaced (Expected) and for its new manifest, the stored
// totals are complete and were counted for the version replaced with the
// inventory's coverage, and the version replaced Read.Path's keys alone: a
// version that listed the folder holding it again (ReplacedHolder) changed
// what no count covered.
func (update InventoryVersionUpdate) FiguresAction(before FiguresStamp) VersionFiguresAction {
	if !update.KeepsOthers {
		return VersionClearsAllFigures
	}
	figures := update.Figures
	if figures == nil || !before.Complete() || update.ReplacedHolder {
		return VersionClearsReplacedRange
	}
	if figures.InventoryID != update.Expected.InventoryID || !before.CountedFor(update.Expected, figures.Coverage) ||
		figures.ManifestSHA256 != update.ManifestSHA256 || figures.Prefix != update.ReplacedPath() {
		return VersionClearsReplacedRange
	}
	return VersionKeepsFigures
}
