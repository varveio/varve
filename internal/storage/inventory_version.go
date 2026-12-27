// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// ErrInventoryVersionChanged refuses a publication made against a version
// of the inventory in use that is no longer current: the storage has
// another inventory in use, or the same one at another manifest. Nothing
// is written; the caller reads the current version again.
var ErrInventoryVersionChanged = errors.New("the inventory version changed; read it again")

// InventoryVersion is one version of an inventory: the inventory and the
// SHA-256 of the manifest that is that version's complete listing.
type InventoryVersion struct {
	InventoryID    extid.Payload
	ManifestSHA256 string
}

// InventoryTotals are an inventory's own totals at one version. Nil is a
// total the version does not know, which the record then holds as null.
type InventoryTotals struct {
	ObjectCount    *int64
	TotalBytes     *int64
	AllocatedBytes *int64
	DatasetBytes   *int64
	LeftOut
}

// AncestorObservation is the observation the caller prepared, against the
// expected version, for a registered path above the path refreshed.
// FromSaved is an observation derived from the path's saved one, which
// therefore must still be from the expected version when it is published.
// Unchanged is a path the new version has no figure for, which keeps the
// observation it has: Record is then not read.
type AncestorObservation struct {
	Path      string
	Record    ObservationRecord
	FromSaved bool
	Unchanged bool
}

// AncestorState is a registered path above the path refreshed, as the
// publishing transaction reads it: when its observation began (nil when
// unknown) and ended (nil for none), its kind, coverage and source (empty for
// none), and the inventory version that observation belongs to
// (ObservationRecord.FromVersion), nil when it belongs to none.
type AncestorState struct {
	Path           string
	ObservedFrom   *time.Time
	ObservedAt     *time.Time
	CurrentThrough *time.Time
	FromReport     bool
	Kind           observation.Kind
	Coverage       observation.Coverage
	Source         ObservationSource
	Version        *InventoryVersion
}

// InventoryVersionUpdate publishes a new version of the storage's
// inventory in use, prepared against Expected: the version's manifest and
// totals, the read of the path refreshed and the registered paths under
// it, and an observation for each registered path above it. Every
// observation it writes is observed when Read ended and belongs to the new
// version (ObservationRecord.FromVersion): the read's keep their source, a
// live read's, and record the version they were written into; those above
// it are read from the inventory at the new manifest, whose rows they are
// summed from.
type InventoryVersionUpdate struct {
	Expected       InventoryVersion
	ManifestSHA256 string

	// PublishedAt is the publication time the new manifest records, which
	// the storage's handle takes with the manifest: a reader refuses a
	// manifest whose time is not its handle's.
	PublishedAt time.Time

	Totals InventoryTotals

	// Coverage is whether the inventory, at the new version, left nothing
	// out, as a fresh listing of the same rows would be judged.
	Coverage InventoryCoverage

	// UnreadEntriesOnly counts the entries the listing could not read when
	// they alone truncate Coverage, judged with it; nil otherwise.
	UnreadEntriesOnly *int64

	Read      PathRead
	Ancestors []AncestorObservation

	// FoundBelow reports whether the child refresh found at least one
	// non-absent entry under the ancestors (such as a Filesystem walk
	// confirming an entry or a Bucket walk finding an object); false when the
	// child range was empty or absent.
	FoundBelow bool

	// Subtree is the range's figure for an unregistered target's receipt.
	Subtree *StatsRecord

	// ReplacedHolder is a version that replaced the keys of the folder
	// holding Read.Path, not those of Read.Path alone: Read.Path was a
	// folder in the version replaced and is now an entry of another kind,
	// which only the listing of the folder holding it states. The entries
	// beside Read.Path were then listed again too.
	ReplacedHolder bool

	// KeepsOthers is a version in which a registered path that is neither
	// at, under nor above ReplacedPath reads as it read in Expected, so
	// that its figure of Expected is the new version's too and is carried
	// to it. A live figure written into Expected is carried by naming the
	// new version in WrittenInto, and stays live. Without it such a figure
	// keeps naming Expected.
	KeepsOthers bool

	// Counted is what the preparation counted of the range the version
	// replaced (VersionCounter), nil for nothing; Figures are the stored
	// totals that keep a Bucket's figures complete through the version
	// (VersionFigures), nil where the version clears them.
	Counted *VersionCount
	Figures *VersionFigures
}

// Check refuses an update no store may write, before anything is read:
// a read of another storage than id, a manifest that is not 64 lowercase
// hexadecimal digits, no publication time, or no stated coverage.
func (update InventoryVersionUpdate) Check(id extid.StorageID) error {
	switch {
	case update.Read.StorageID != id:
		return errors.New("inventory version: the read is of another storage")
	case !ValidSHA256(update.ManifestSHA256):
		return errors.New("inventory version: the manifest's SHA-256 is not 64 lowercase hexadecimal digits")
	case update.PublishedAt.IsZero():
		return errors.New("inventory version: the manifest has no publication time")
	case update.Coverage != InventoryCoverageFull && update.Coverage != InventoryCoverageTruncated:
		return errors.New("inventory version: the inventory's coverage is not stated")
	}
	return nil
}

// Version is the version the update publishes.
func (update InventoryVersionUpdate) Version() InventoryVersion {
	return InventoryVersion{InventoryID: update.Expected.InventoryID, ManifestSHA256: update.ManifestSHA256}
}

// ReplacedPath is the path whose range of keys the version replaced:
// Read.Path, or the folder holding it for a version that replaced that
// folder's keys (ReplacedHolder). A registered path at, under or above it
// has a figure the version may have changed; any other holds none of the
// keys replaced.
func (update InventoryVersionUpdate) ReplacedPath() string {
	above := PathAndAbove(update.Read.StorageID, update.Read.Path)
	if !update.ReplacedHolder || len(above) < 2 {
		return update.Read.Path
	}
	return above[1]
}

// VersionRead is Read as the new version publishes it: a live read
// written into the new version. It is settled like any read
// (PathRead.Settle).
func (update InventoryVersionUpdate) VersionRead() PathRead {
	read := update.Read
	version := update.Version()
	read.Source, read.InventoryID, read.Run = ObservationSourceLive, nil, ""
	read.WrittenInto = &version
	return read
}

// ancestorRecord is the observation of a registered path above the read
// as the new version publishes it: preserving its ObservedFrom (nil when
// unknown) and ObservedAt (defaulting to Read.EndedAt when zero), and read
// from the inventory at the new manifest.
func (update InventoryVersionUpdate) ancestorRecord(record ObservationRecord) ObservationRecord {
	version := update.Version()
	record.ObservedFrom = datedInstantPtr(record.ObservedFrom)
	if record.ObservedAt.IsZero() {
		record.ObservedAt = Instant(update.Read.EndedAt)
	} else {
		record.ObservedAt = Instant(record.ObservedAt)
	}
	// Newly recomputed ancestor observation: always derive CurrentThroughAt
	// from the final ObservedAt and FromReport rather than retaining a stale
	// cutoff copied from a prior observation.
	record.CurrentThroughAt = Instant(ComputeCurrentThrough(record.ObservedAt, record.FromReport))
	record.Source = ObservationSourceInventory
	record.InventoryID = &version.InventoryID
	record.Run = version.ManifestSHA256
	record.WrittenInto = nil
	return record
}

// SettleAncestors gives what the update writes for each registered path
// above Read.Path, rows being those paths as the publishing transaction
// reads them. Each prepared ancestor is settled by ShouldReplaceObservation
// (with WrittenInto set to the new version, and FindBelowAt set to Read.BeganAt
// when FoundBelow is true); one prepared as unchanged keeps what it has.
// A path the caller prepared nothing for, registered since it prepared,
// refuses the publication with errPathRegisteredDuringRead, and one whose
// prepared observation came from its saved one, which is no longer from
// the expected version, with ErrInventoryVersionChanged: the caller reads
// again. A prepared path no longer registered is passed over.
func (update InventoryVersionUpdate) SettleAncestors(rows []AncestorState) ([]PathPublication, error) {
	above := make(map[string]bool)
	for _, path := range PathAndAbove(update.Read.StorageID, update.Read.Path)[1:] {
		above[path] = true
	}
	prepared := make(map[string]AncestorObservation, len(update.Ancestors))
	for _, ancestor := range update.Ancestors {
		if _, seen := prepared[ancestor.Path]; seen {
			return nil, errors.New("inventory version: an ancestor is prepared twice")
		}
		if !above[ancestor.Path] {
			return nil, errors.New("inventory version: a prepared path is not above the path refreshed")
		}
		prepared[ancestor.Path] = ancestor
	}

	version := update.Version()
	opts := SettleOptions{WrittenInto: &version}
	if update.FoundBelow && !update.Read.BeganAt.IsZero() {
		began := Instant(update.Read.BeganAt)
		opts.FindBelowAt = &began
	}
	publications := make([]PathPublication, 0, len(rows))
	for _, row := range rows {
		ancestor, ok := prepared[row.Path]
		if !ok {
			return nil, errPathRegisteredDuringRead
		}
		if ancestor.Unchanged {
			continue
		}
		rec := update.ancestorRecord(ancestor.Record)
		var inventoryID *extid.Payload
		if row.Version != nil {
			inventoryID = &row.Version.InventoryID
		}
		existing := ExistingObservation{
			ObservedFrom:   row.ObservedFrom,
			ObservedAt:     row.ObservedAt,
			CurrentThrough: row.CurrentThrough,
			FromReport:     row.FromReport,
			Kind:           row.Kind,
			Coverage:       row.Coverage,
			Source:         row.Source,
			InventoryID:    inventoryID,
		}
		candidate := CandidateObservation{
			ObservedFrom:   rec.ObservedFrom,
			ObservedAt:     rec.ObservedAt,
			CurrentThrough: &rec.CurrentThroughAt,
			FromReport:     rec.FromReport,
			Kind:           rec.Kind,
			Coverage:       rec.Coverage,
			Source:         rec.Source,
			InventoryID:    rec.InventoryID,
		}
		if !ShouldReplaceObservation(existing, candidate, opts) {
			continue
		}
		if ancestor.FromSaved && (row.Version == nil || *row.Version != update.Expected) {
			return nil, ErrInventoryVersionChanged
		}
		publications = append(publications, PathPublication{Path: row.Path, Record: rec})
	}
	return publications, nil
}

// Version is the inventory version a read from the inventory in use read,
// and false for a live read.
func (read PathRead) Version() (InventoryVersion, bool) {
	if read.Source != ObservationSourceInventory || read.InventoryID == nil {
		return InventoryVersion{}, false
	}
	return InventoryVersion{InventoryID: *read.InventoryID, ManifestSHA256: read.Run}, true
}
