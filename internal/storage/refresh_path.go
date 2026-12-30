// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// PathRefreshRequest is a refresh of one path (refreshPath). A
// nil member was not given. MaxDuration is at least one second and
// MaxEntries at least one; the caller checks the form of each.
type PathRefreshRequest struct {
	Source              *EntrySource
	ExpectedInventoryID *extid.Payload
	RequireFull         *bool
	MaxDuration         *time.Duration
	MaxEntries          *int64
	Anonymous           *bool
}

// UnchangedReason is the rule that kept a path's observation as it was.
type UnchangedReason string

const (
	// UnchangedSuperseded is a path whose stored observation beat this
	// read under ShouldReplaceObservation.
	UnchangedSuperseded UnchangedReason = "superseded"

	// UnchangedNotReached is a path the read does not speak for: it found
	// nothing there and left something out.
	UnchangedNotReached UnchangedReason = "not_reached"

	// UnchangedRegisteredLater is a path at which the read found nothing,
	// having left nothing out, registered after the read began.
	UnchangedRegisteredLater UnchangedReason = "registered_later"
)

// unchangedUncaptured is a path the read was not asked about and that
// it does not speak for otherwise; Settle refuses it or keeps it as
// not_reached (PathRead.KeepUncaptured).
const unchangedUncaptured UnchangedReason = "uncaptured"

// UnchangedPath is a path a refresh served and left as it was.
type UnchangedPath struct {
	Path   string
	Reason UnchangedReason
}

const (
	codeIncompleteCoverage = apierr.CodeIncompleteCoverage
	codeInventoryNotUsable = apierr.CodeInventoryNotUsable
	codeStorageNotListable = apierr.CodeStorageNotListable
)

// ErrFilesystemRootNotOpened is a live reader's failure to open, or to
// stat, the root of the Filesystem it reads: the storage cannot be reached
// (STORAGE_UNREACHABLE), whether or not it expects a marker.
var ErrFilesystemRootNotOpened = errors.New("the Filesystem's root cannot be opened")

// maxUnchangedNamed is how many unchanged paths an answer names.
const maxUnchangedNamed = 20

// PathRefreshResult is what one refresh published. ObservedAt is the end
// of the read; Unchanged names the first twenty paths that kept what they
// had, in byte order. ReplacedFullObservedAt is when the path named's
// earlier observation ended, when that one was full and this read gave it
// a truncated one; otherwise nil.
type PathRefreshResult struct {
	// Subtree holds the new version’s figures for an unregistered target only.
	Subtree *StatsRecord

	// FolderRead is, for an unregistered target only, the read's own
	// observation of the path named, whose coverage, unread entries and
	// exclusions the answer gives beside Subtree.
	FolderRead *ObservationRecord

	Source                 EntrySource
	InventoryID            *extid.Payload
	ObservedAt             time.Time
	UpdatedCount           int64
	UnchangedCount         int64
	Unchanged              []UnchangedPath
	ReplacedFullObservedAt *time.Time
}

// InventoryInUse is the inventory a storage has in use, as its record
// holds it, with the handle of its listing read in the same snapshot.
// Truncated is a listing that left something out (result.coverage
// truncated, or none recorded). A listing time the record lacks is nil,
// and so is Handle when the storage has none. Totals are the inventory's
// own totals as its row holds them, but for the dataset's size, which is
// not read.
type InventoryInUse struct {
	ID                extid.Payload
	Completed         bool
	Truncated         bool
	FromReport        bool
	Totals            InventoryTotals
	ListingStartedAt  *time.Time
	ListingFinishedAt *time.Time
	Handle            *InventoryHandleRecord
}

// RegisteredPathState is a registered path's row as a refresh settles it:
// when its observation began (nil when unknown) and ended (nil for none),
// its kind, coverage and source (empty for none), the inventory that
// observation names (read from it or written into it, nil for none), and when
// it was registered.
type RegisteredPathState struct {
	Path           string
	ObservedFrom   *time.Time
	ObservedAt     *time.Time
	CurrentThrough *time.Time
	FromReport     bool
	Kind           observation.Kind
	Coverage       observation.Coverage
	Source         ObservationSource
	InventoryID    *extid.Payload
	RegisteredAt   time.Time

	// Automatic is an automatic registration: the read writes its
	// observation, and answers for it as for a folder that is not
	// registered, counting it nowhere.
	Automatic bool
}

// PathRead is what one read of storage found, waiting to be settled against
// the registered paths as they are when it publishes (Settle). Found holds
// the observation of each path at which the read found something; Captured
// the paths the read was asked about, registered when it began. WrittenInto
// is the version of the inventory in use a refresh of a folder wrote the
// read into, nil for none.
type PathRead struct {
	StorageID   extid.StorageID
	Path        string
	Source      ObservationSource
	InventoryID *extid.Payload
	Run         string
	WrittenInto *InventoryVersion
	BeganAt     time.Time
	EndedAt     time.Time
	// FromReport is a read from an inventory that is a store's own report.
	FromReport  bool
	LeftOut     bool
	RequireFull bool
	Captured    map[string]bool
	Found       map[string]ObservationRecord
	// PathWindows holds optional per-path evidence windows [From, At], such as
	// those derived from an inventory's surviving RefreshedRanges. When present
	// for a path, its window overrides [BeganAt, EndedAt] for both found and
	// absent outcomes at that path.
	PathWindows map[string]ObservationWindow
	// Blocked identifies captured paths for which the read cannot prove absence.
	Blocked map[string]bool

	// Unwalked identifies found paths whose entry the read's walk never
	// handed on: the read found them by their lookup alone
	// (observation.TargetResult.Unwalked).
	Unwalked map[string]bool

	// LeftOutByDesign identifies captured paths at or under the
	// inventory's own folder, which the walk written into it leaves out
	// (observation.TargetResult.LeftOutByDesign): each is kept as it is
	// (not_reached), and none makes require_full refuse the read.
	LeftOutByDesign map[string]bool

	// KeepUncaptured settles a path the read was not asked about, having
	// been registered after the read captured its paths, as not_reached;
	// without it such a path refuses the settlement with
	// errPathRegisteredDuringRead, so that the caller reads again.
	KeepUncaptured bool

	// UnregisteredTarget excludes the anchor from settlement. Such a read
	// that left something out publishes only when written into a version
	// (WrittenInto) and without RequireFull.
	UnregisteredTarget bool

	// StorageEmpty is of a live read that found no file at Path nor anywhere in
	// the storage (FoundStorageEmpty), nil for any other.
	StorageEmpty *EmptyStorage

	// ClientRead is a read a client made and sent. It publishes only while a
	// client reads the storage (CheckClientRead), as the publishing transaction
	// finds it.
	ClientRead bool
}

// errPathRegisteredDuringRead refuses to settle a read that left nothing
// out against a path it was not asked about: the read cannot say what is
// there, though the path is registered when it publishes.
var errPathRegisteredDuringRead = errors.New("refresh: a path was registered under the read while it read")

// PathPublication is one observation a settled read writes.
type PathPublication struct {
	Path   string
	Record ObservationRecord
}

// ErrObservationKindInvalid refuses an observation of a kind the storage
// cannot hold (observation.KindValidFor), such as an object in a
// Filesystem: every read that decodes the row would fail, so a listing or
// a query that includes its path would too.
var ErrObservationKindInvalid = errors.New("observation kind is invalid for storage resource")

// CheckPublications refuses, with ErrObservationKindInvalid, publications
// to a storage of type resource of which one is of a kind it cannot hold: a
// store checks them all before it writes any.
func CheckPublications(resource extid.Type, publications []PathPublication) error {
	for _, publication := range publications {
		if !observation.KindValidFor(resource, publication.Record.Kind) {
			return ErrObservationKindInvalid
		}
	}
	return nil
}

// CheckRegistrationObservation refuses an observation of one registration
// of a kind a storage of type resource cannot hold, or from no known
// source.
func CheckRegistrationObservation(resource extid.Type, record ObservationRecord) error {
	if !observation.KindValidFor(resource, record.Kind) {
		return ErrObservationKindInvalid
	}
	if record.Source != ObservationSourceLive && record.Source != ObservationSourceInventory {
		return errors.New("observation source is invalid")
	}
	return nil
}

// SettledRead is a read settled against the rows: what it writes and the
// answer it gives.
type SettledRead struct {
	Publications []PathPublication
	Result       PathRefreshResult
}

// Settle applies refreshPath's rules (api/v1/spec/api/refreshPath-publication.md#what-a-read-publishes) to every
// registered path the read serves, rows being the path named and the
// registered paths under it, in byte order, as they are inside the
// publishing transaction. Each is settled by the first rule that applies:
// a stored observation that beats the read under ShouldReplaceObservation is
// kept (superseded); a path at which the read found something gets that,
// whole; a path the read does not speak for is kept (not_reached); a path
// registered before the read's window began is absent; any other is kept
// (registered_later). A path
// registered after the read captured its paths, which a read that left
// nothing out does not otherwise speak for, refuses the settlement with
// errPathRegisteredDuringRead, so that the caller reads it too; with
// KeepUncaptured it is kept (not_reached). A read of an unregistered target
// that is now registered by hand is refused so whatever KeepUncaptured says.
// With RequireFull, a truncated
// or a not_reached path refuses the whole read with INCOMPLETE_COVERAGE,
// as does a read of an unregistered target that left something out with
// RequireFull, or without it when the read is written into no version.
// When the path named had a full observation and gets a truncated one,
// the answer carries when the full one ended (ReplacedFullObservedAt).
//
// An observation from an inventory always names the inventory: a read from
// one without its ID is refused, whatever the schema admits.
func (read PathRead) Settle(rows []RegisteredPathState) (SettledRead, error) {
	if read.Source == ObservationSourceInventory && (read.InventoryID == nil || read.Run == "") {
		return SettledRead{}, errors.New("refresh: a read from an inventory must name the inventory and its run")
	}
	if read.Source != ObservationSourceInventory && read.InventoryID != nil {
		return SettledRead{}, errors.New("refresh: a live read names no inventory")
	}

	settled := SettledRead{Result: PathRefreshResult{InventoryID: read.InventoryID, ObservedAt: read.EndedAt, Unchanged: []UnchangedPath{}}}
	var truncated, notReached int64
	var unregisteredRefused bool
	for _, row := range rows {
		if read.UnregisteredTarget && row.Path == read.Path {
			if row.Automatic {
				// An automatic registration counts as none.
				continue
			}
			if read.ClientRead {
				// Client reads check registration conflicts before coverage.
				return SettledRead{}, errPathRegisteredDuringRead
			}
			// Check coverage (step 2) before refusing for the registration (step 3).
			unregisteredRefused = true
			continue
		}
		record, reason := read.settleOne(row)
		if reason == unchangedUncaptured {
			if !read.KeepUncaptured {
				if read.UnregisteredTarget && !read.ClientRead {
					unregisteredRefused = true
					continue
				}
				return SettledRead{}, errPathRegisteredDuringRead
			}
			reason = UnchangedNotReached
		}
		// Written, and counted nowhere (RegisteredPathState.Automatic).
		if row.Automatic {
			if reason == "" {
				settled.Publications = append(settled.Publications, PathPublication{Path: row.Path, Record: record})
			}
			continue
		}
		if reason != "" {
			settled.Result.UnchangedCount++
			if reason == UnchangedNotReached && !read.LeftOutByDesign[row.Path] {
				notReached++
			}
			if len(settled.Result.Unchanged) < maxUnchangedNamed {
				settled.Result.Unchanged = append(settled.Result.Unchanged, UnchangedPath{Path: row.Path, Reason: reason})
			}
			continue
		}

		if record.Coverage == observation.CoverageTruncated {
			truncated++
			if row.Path == read.Path && row.Coverage == observation.CoverageFull {
				settled.Result.ReplacedFullObservedAt = row.ObservedAt
			}
		}
		settled.Result.UpdatedCount++
		settled.Publications = append(settled.Publications, PathPublication{Path: row.Path, Record: record})
	}

	// A read of an unregistered folder that left something out publishes
	// only as written into a version that records where (WrittenInto), and
	// never with require_full.
	folderLeftOut := read.UnregisteredTarget && read.LeftOut && (read.RequireFull || read.WrittenInto == nil)
	if folderLeftOut || (read.RequireFull && truncated+notReached > 0) {
		message := "the read could not read everything, and require_full publishes nothing then"
		reason := "require_full"
		if folderLeftOut {
			message = "the folder could not be read in full, so nothing was written"
		}
		// The unregistered folder rule takes precedence over require_full.
		if read.UnregisteredTarget {
			reason = "not_registered"
		}

		details := map[string]any{
			"storage_id":        read.StorageID.String(),
			"path":              read.Path,
			"truncated_count":   truncated,
			"not_reached_count": notReached,
			"reason":            reason,
		}
		return SettledRead{}, apierr.New(codeIncompleteCoverage, message, details)
	}
	if unregisteredRefused {
		return SettledRead{}, errPathRegisteredDuringRead
	}
	return settled, nil
}

// SettleRegistered is Settle for a read whose path must be registered by hand:
// rows without a manual registration at read.Path are ErrPathRecordNotFound.
func (read PathRead) SettleRegistered(rows []RegisteredPathState) (SettledRead, error) {
	if len(rows) == 0 || rows[0].Path != read.Path || rows[0].Automatic {
		return SettledRead{}, ErrPathRecordNotFound
	}
	return read.Settle(rows)
}

// settleOne is one path's observation, or the reason it keeps what it has.
func (read PathRead) settleOne(row RegisteredPathState) (ObservationRecord, UnchangedReason) {
	// Registered after the read captured its paths, so the read cannot say whether
	// it found something there. For a client's read this runs before freshness so
	// a path registered and measured since the plan is refused as path_registered
	// (or kept as not_reached with allow_new_registrations) rather than superseded.
	uncaptured := !read.Captured[row.Path]
	if uncaptured && read.ClientRead {
		return ObservationRecord{}, unchangedUncaptured
	}
	foundRecord, found := read.Found[row.Path]
	window := read.windowFor(row.Path)

	candThrough := Instant(ComputeCurrentThrough(window.At, read.FromReport))
	candidate := CandidateObservation{
		ObservedFrom:   window.From,
		ObservedAt:     window.At,
		CurrentThrough: &candThrough,
		FromReport:     read.FromReport,
		Source:         read.Source,
		InventoryID:    read.InventoryID,
	}
	switch {
	case found:
		candidate.Kind = foundRecord.Kind
		candidate.Coverage = foundRecord.Coverage
	case read.LeftOut || read.Blocked[row.Path]:
		candidate.Coverage = observation.CoverageTruncated
	default:
		candidate.Kind = observation.KindAbsent
		candidate.Coverage = observation.CoverageFull
	}
	existing := ExistingObservation{
		ObservedFrom:   row.ObservedFrom,
		ObservedAt:     row.ObservedAt,
		CurrentThrough: row.CurrentThrough,
		FromReport:     row.FromReport,
		Kind:           row.Kind,
		Coverage:       row.Coverage,
		Source:         row.Source,
		InventoryID:    row.InventoryID,
	}
	if !ShouldReplaceObservation(existing, candidate, SettleOptions{WrittenInto: read.WrittenInto}) {
		return ObservationRecord{}, UnchangedSuperseded
	}

	if found {
		return read.stamped(foundRecord, window), ""
	}
	if read.LeftOut || read.Blocked[row.Path] {
		return ObservationRecord{}, UnchangedNotReached
	}
	if uncaptured {
		return ObservationRecord{}, unchangedUncaptured
	}
	if window.From == nil {
		return ObservationRecord{}, UnchangedRegisteredLater
	}
	if cmp := CompareTimes(&row.RegisteredAt, window.From); cmp == TimeEqual || cmp == TimeLater {
		return ObservationRecord{}, UnchangedRegisteredLater
	}
	return read.stamped(ObservationRecord{Kind: observation.KindAbsent, Coverage: observation.CoverageFull}, window), ""
}

// windowFor is the evidence window [From, At] read uses for path: an explicit
// per-path window from PathWindows (populated for inventory reads with
// RefreshedRanges), else the read's own [BeganAt, EndedAt] (with From capped
// at CurrentThrough(At, true) for a store's own report, while At remains the
// report's stated time).
func (read PathRead) windowFor(path string) ObservationWindow {
	if window, ok := read.PathWindows[path]; ok {
		at := Instant(read.EndedAt)
		if !window.At.IsZero() {
			at = Instant(window.At)
		}
		from := datedInstantPtr(window.From)
		if read.FromReport && from != nil {
			if end := Instant(CurrentThrough(at, true)); from.After(end) {
				from = &end
			}
		}
		return ObservationWindow{From: from, At: at}
	}
	var from *time.Time
	if !read.BeganAt.IsZero() {
		began := CurrentThrough(read.BeganAt, read.FromReport)
		from = InstantPtr(&began)
	}
	return ObservationWindow{From: from, At: Instant(read.EndedAt)}
}

// stamped is record as this read publishes it: stamped with window,
// current_through, and the read's source, report flag and inventory identity.
func (read PathRead) stamped(record ObservationRecord, window ObservationWindow) ObservationRecord {
	record.ObservedFrom = window.From
	record.ObservedAt = window.At
	record.CurrentThroughAt = Instant(ComputeCurrentThrough(window.At, read.FromReport))
	record.FromReport = read.FromReport
	record.Source = read.Source
	record.Run = read.Run
	record.InventoryID = read.InventoryID
	record.WrittenInto = read.WrittenInto
	return record
}
