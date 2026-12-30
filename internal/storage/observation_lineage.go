// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/extid"
)

// ObservationLineage maps between the logical manifest of a storage's
// inventory in use and the stored observation lineage stamp written on path
// rows that belong to that version. Carrying versions advance the handle's
// manifest in O(1) while untouched rows keep the carried lineage stamp; reads
// translate the lineage stamp back to the current manifest, and writes map the
// current manifest to the lineage stamp while refusing a late writer whose
// manifest collides with an older carried lineage stamp.
//
// The zero value is inactive and passes every stamp through unchanged.
type ObservationLineage struct {
	inventoryID extid.Payload
	manifest    string
	lineage     string
	active      bool
}

// NewObservationLineage returns an active ObservationLineage for inventoryID
// at manifest with stored stamp lineage. When manifest is empty, it returns an
// inactive zero value. When lineage is empty, it defaults to manifest.
func NewObservationLineage(inventoryID extid.Payload, manifest, lineage string) ObservationLineage {
	if manifest == "" {
		return ObservationLineage{}
	}
	if lineage == "" {
		lineage = manifest
	}
	return ObservationLineage{
		inventoryID: inventoryID,
		manifest:    manifest,
		lineage:     lineage,
		active:      true,
	}
}

// Active reports whether l tracks an active inventory handle lineage.
func (l ObservationLineage) Active() bool { return l.active }

// InventoryID is the inventory in use that l tracks, or the zero payload when
// l is inactive.
func (l ObservationLineage) InventoryID() extid.Payload { return l.inventoryID }

// Manifest is the logical current manifest of the inventory in use, or "" when
// l is inactive.
func (l ObservationLineage) Manifest() string { return l.manifest }

// Lineage is the stored observation lineage stamp representing Manifest on
// path rows, or "" when l is inactive.
func (l ObservationLineage) Lineage() string { return l.lineage }

// NeedsMaterialize reports whether l is active and carries a lineage stamp
// distinct from its current manifest. A store must materialize l.Manifest()
// onto path rows carrying l.Lineage() before replacing or detaching the handle
// or advancing past a non-carrying version.
func (l ObservationLineage) NeedsMaterialize() bool {
	return l.active && l.lineage != l.manifest
}

// ReadStamp translates a stored observation stamp of inventoryID back to the
// handle's current manifest when it names the active lineage. Any other
// inventory, nil inventoryID, or non-matching stamp is returned unchanged.
func (l ObservationLineage) ReadStamp(inventoryID *extid.Payload, stamp string) string {
	if l.active && inventoryID != nil && *inventoryID == l.inventoryID && stamp == l.lineage {
		return l.manifest
	}
	return stamp
}

// TranslateObservation translates any stored lineage stamp on record (both an
// inventory observation's Run and a live observation's WrittenInto manifest)
// back to the handle's current manifest. A nil record or inactive lineage is
// a no-op.
func (l ObservationLineage) TranslateObservation(record *ObservationRecord) {
	if record == nil || !l.active {
		return
	}
	if record.Source == ObservationSourceInventory && record.InventoryID != nil && record.Run != "" {
		record.Run = l.ReadStamp(record.InventoryID, record.Run)
	}
	if record.WrittenInto != nil {
		record.WrittenInto.ManifestSHA256 = l.ReadStamp(&record.WrittenInto.InventoryID, record.WrittenInto.ManifestSHA256)
	}
}

// WriteStamp maps a logical manifest stamp being written for inventoryID to
// the stored stamp for path rows. A write naming the current version of the
// inventory in use stores the active lineage stamp so future carrying versions
// advance it in O(1). A write naming a replaced version that collides with the
// active lineage stamp (when lineage != manifest) is refused with
// ErrInventoryVersionChanged so a late writer cannot spoof the current
// version. Unrelated inventories, nil inventoryID, and other historical
// manifests pass through unchanged.
func (l ObservationLineage) WriteStamp(inventoryID *extid.Payload, manifest string) (string, error) {
	if !l.active || inventoryID == nil || *inventoryID != l.inventoryID {
		return manifest, nil
	}
	if manifest == l.manifest {
		return l.lineage, nil
	}
	if manifest == l.lineage {
		return "", ErrInventoryVersionChanged
	}
	return manifest, nil
}

// TranslateWriteObservation translates any version stamp on record in place
// for storage under l. On error (ErrInventoryVersionChanged), record is left
// unchanged. When WrittenInto is translated, a new InventoryVersion value is
// allocated so caller-owned pointers are not mutated through aliasing.
func (l ObservationLineage) TranslateWriteObservation(record *ObservationRecord) error {
	if record == nil || !l.active {
		return nil
	}
	var (
		updateRun bool
		runStamp  string
	)
	if record.Source == ObservationSourceInventory && record.InventoryID != nil && record.Run != "" {
		stamp, err := l.WriteStamp(record.InventoryID, record.Run)
		if err != nil {
			return err
		}
		runStamp = stamp
		updateRun = true
	}
	if record.WrittenInto != nil {
		stamp, err := l.WriteStamp(&record.WrittenInto.InventoryID, record.WrittenInto.ManifestSHA256)
		if err != nil {
			return err
		}
		written := *record.WrittenInto
		written.ManifestSHA256 = stamp
		record.WrittenInto = &written
	}
	if updateRun {
		record.Run = runStamp
	}
	return nil
}

// LineageAction is what publishing a new version of a storage's inventory in
// use does to the observation lineage stamp on path rows and the handle
// (PlanLineageUpdate). The zero value materializes any carried lineage before
// advancing to the new manifest.
type LineageAction uint8

const (
	// LineageMaterialize writes current.Manifest() onto any path rows still
	// carrying current.Lineage() (when current.NeedsMaterialize()) and advances
	// the handle's lineage to update.ManifestSHA256. Used when update does not
	// keep other paths, replaces the storage root, or has no active matching
	// lineage.
	LineageMaterialize LineageAction = iota

	// LineageCarry keeps current.Lineage() on the handle without touching any
	// un-updated path rows (O(1)). Used when update keeps other paths,
	// replaces a non-root path, and no un-updated path at, under, or above
	// ReplacedPath still carries current.Lineage().
	LineageCarry

	// LineagePinUnupdated pins the un-updated paths at, under, or above
	// ReplacedPath from current.Lineage() to update.Expected.ManifestSHA256
	// and keeps current.Lineage() on the handle so untouched paths outside
	// ReplacedPath advance in O(1). Used on carrying hops after the first
	// (current.Lineage() != update.Expected.ManifestSHA256) when un-updated
	// paths around ReplacedPath remain.
	LineagePinUnupdated

	// LineageRebaseOutside rebases path rows outside ReplacedPath from
	// update.Expected.ManifestSHA256 to update.ManifestSHA256 and advances the
	// handle's lineage to update.ManifestSHA256 so un-updated rows around
	// ReplacedPath keep naming update.Expected.ManifestSHA256 verbatim. Used
	// only on the first carrying hop of a lineage
	// (current.Lineage() == update.Expected.ManifestSHA256) when un-updated
	// paths around ReplacedPath remain.
	LineageRebaseOutside
)

// PlanLineageUpdate decides the lineage transition action and the handle's
// resulting observation_lineage_sha256 when publishing update against current,
// given unupdatedCount un-updated path rows at, under, or above
// update.ReplacedPath() that still hold current.Lineage().
//
// Callers must already have verified in the same transaction that the handle's
// current manifest equals update.Expected.ManifestSHA256 (otherwise a stale
// expected manifest matching current.Lineage() could choose
// LineageRebaseOutside).
//
// A store may call PlanLineageUpdate with unupdatedCount == 0 before querying
// un-updated paths: it returns LineageMaterialize if and only if the update
// cannot carry lineage regardless of un-updated paths.
func PlanLineageUpdate(current ObservationLineage, update InventoryVersionUpdate, unupdatedCount int) (action LineageAction, targetLineage string) {
	if !update.KeepsOthers || update.ReplacedPath() == "" || !current.active || current.inventoryID != update.Expected.InventoryID {
		return LineageMaterialize, update.ManifestSHA256
	}
	if unupdatedCount <= 0 {
		return LineageCarry, current.lineage
	}
	if current.lineage != update.Expected.ManifestSHA256 {
		return LineagePinUnupdated, current.lineage
	}
	return LineageRebaseOutside, update.ManifestSHA256
}

// StoredObservationProvenance is the unified (InventoryID, VersionStamp)
// column pair persisted on a path row for an observation according to its
// source:
//   - ObservationSourceInventory: optional InventoryID and required 64-hex Run.
//   - ObservationSourceLive: either both empty or both populated from WrittenInto.
type StoredObservationProvenance struct {
	InventoryID  *extid.Payload
	VersionStamp string
}

// EncodeObservationProvenance maps record's source-specific provenance fields
// to the unified (InventoryID, VersionStamp) column pair stored in SQLite and
// PostgreSQL.
func EncodeObservationProvenance(record ObservationRecord) StoredObservationProvenance {
	if record.Source == ObservationSourceInventory {
		var id *extid.Payload
		if record.InventoryID != nil {
			copied := *record.InventoryID
			id = &copied
		}
		return StoredObservationProvenance{
			InventoryID:  id,
			VersionStamp: record.Run,
		}
	}
	if record.WrittenInto == nil {
		return StoredObservationProvenance{}
	}
	copied := record.WrittenInto.InventoryID
	return StoredObservationProvenance{
		InventoryID:  &copied,
		VersionStamp: record.WrittenInto.ManifestSHA256,
	}
}

// DecodeObservationProvenance validates the stored (source, inventoryID,
// versionStamp) tuple and populates obs.Source, obs.InventoryID, obs.Run, and
// obs.WrittenInto.
func DecodeObservationProvenance(obs *ObservationRecord, source ObservationSource, inventoryID *extid.Payload, versionStamp string) error {
	switch source {
	case ObservationSourceInventory:
		if len(versionStamp) != 64 {
			return errors.New("database contains invalid observation run")
		}
		var id *extid.Payload
		if inventoryID != nil {
			copied := *inventoryID
			id = &copied
		}
		obs.Source = source
		obs.InventoryID = id
		obs.Run = versionStamp
		obs.WrittenInto = nil
		return nil
	case ObservationSourceLive:
		obs.Source = source
		obs.InventoryID = nil
		obs.Run = ""
		if inventoryID == nil && versionStamp == "" {
			obs.WrittenInto = nil
			return nil
		}
		if inventoryID == nil || len(versionStamp) != 64 {
			return errors.New("database contains an invalid inventory version of an observation")
		}
		obs.WrittenInto = &InventoryVersion{
			InventoryID:    *inventoryID,
			ManifestSHA256: versionStamp,
		}
		return nil
	default:
		return fmt.Errorf("database contains invalid observation source %q", source)
	}
}
