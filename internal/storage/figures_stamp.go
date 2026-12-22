// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "github.com/varveio/varve/internal/extid"

// FiguresStamp is what a Bucket's stored totals were counted for and what
// they are checked against, read in one snapshot of the record
// (docs/internals/record.md, "Stored totals"). It is the one place that
// decides when they are valid, so that every store decides it alike, and
// of any storage, which version of its inventory is in use (InUse). A
// manifest that is not recorded is "".
type FiguresStamp struct {
	// Generation is the storage's registration generation now, which
	// every registration and unregistration moves.
	Generation int64

	// InventoryID is the storage's inventory in use, nil for none, and
	// InventoryManifestSHA256 and Coverage its manifest and coverage on
	// the inventory's row.
	InventoryID             *extid.Payload
	InventoryManifestSHA256 string
	Coverage                InventoryCoverage

	// HandleManifestSHA256 is the manifest on the storage's handle: the
	// version of the inventory in use that its reads serve.
	HandleManifestSHA256 string

	// FiguresManifestSHA256 and FiguresGeneration are the manifest and
	// the registration generation the stored totals were counted for, ""
	// and nil where they are not stamped.
	FiguresManifestSHA256 string
	FiguresGeneration     *int64

	// ProfilesManifestSHA256 is the manifest whose keys every stored
	// profile holds.
	ProfilesManifestSHA256 string
}

// Complete reports whether the stored totals are complete: counted for
// the inventory in use at its handle's manifest, which is also the
// manifest on the inventory's row and that of the stored profiles, and
// for the registered paths the storage has now. Readers take stored
// totals as absent otherwise, and a writer that registers or unregisters
// a path keeps them exact only while they are complete.
func (stamp FiguresStamp) Complete() bool {
	manifest := stamp.HandleManifestSHA256
	return stamp.InventoryID != nil && manifest != "" &&
		stamp.InventoryManifestSHA256 == manifest &&
		stamp.FiguresManifestSHA256 == manifest &&
		stamp.ProfilesManifestSHA256 == manifest &&
		stamp.FiguresGeneration != nil && *stamp.FiguresGeneration == stamp.Generation
}

// HandleVersion is the version of the inventory in use that its handle
// names, false where there is no inventory in use or the handle has no
// manifest. A reader serves a stored profile, and the patterns beside it,
// only when it was counted from this version, complete or not: a
// profile's count of files is a hint even when the registered paths
// moved since. A store reads them with this version pushed down.
func (stamp FiguresStamp) HandleVersion() (InventoryVersion, bool) {
	if stamp.InventoryID == nil || stamp.HandleManifestSHA256 == "" {
		return InventoryVersion{}, false
	}
	return InventoryVersion{InventoryID: *stamp.InventoryID, ManifestSHA256: stamp.HandleManifestSHA256}, true
}

// CountedFor reports whether the stored totals are stamped as counted
// for version, the inventory in use at the manifest stamped on them, and
// for an inventory of coverage; never where they are not stamped. A write
// that keeps them exact with figures read for one version and coverage,
// as of a registration or of a new version of the inventory, writes
// nothing otherwise. It does not say they are complete: the registration
// generation and the other manifests are Complete's, which the caller
// checks first.
func (stamp FiguresStamp) CountedFor(version InventoryVersion, coverage InventoryCoverage) bool {
	return stamp.InventoryID != nil && *stamp.InventoryID == version.InventoryID &&
		stamp.FiguresManifestSHA256 != "" && stamp.FiguresManifestSHA256 == version.ManifestSHA256 &&
		stamp.Coverage == coverage
}

// InUse reports whether version is the one in use: the storage's
// inventory in use, at version's manifest on both the inventory's row and
// its handle. A write prepared against a version, as a refresh read from
// it or a publication of stored totals, writes only while it is in use.
func (stamp FiguresStamp) InUse(version InventoryVersion) bool {
	return stamp.InventoryID != nil && *stamp.InventoryID == version.InventoryID &&
		stamp.InventoryManifestSHA256 != "" && stamp.InventoryManifestSHA256 == version.ManifestSHA256 &&
		stamp.HandleManifestSHA256 != "" && stamp.HandleManifestSHA256 == version.ManifestSHA256
}

// CheckPublication refuses, with a FiguresChangedError, a publication of
// stored totals counted for version at registration generation
// generation, where version is not in use (InUse,
// FiguresInventoryChanged), or else the registration generation is not
// generation (FiguresRegistrationsChanged). It does not look at what the
// stored totals were counted for before: a publication replaces them.
func (stamp FiguresStamp) CheckPublication(version InventoryVersion, generation int64) error {
	switch {
	case !stamp.InUse(version):
		return &FiguresChangedError{Change: FiguresInventoryChanged, Current: stamp.InventoryID}
	case stamp.Generation != generation:
		return &FiguresChangedError{Change: FiguresRegistrationsChanged, Current: stamp.InventoryID}
	}
	return nil
}
