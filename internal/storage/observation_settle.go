// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// ObservationWindow is the time interval [From, At] of evidence contributing
// to one path's observation. A nil From means the earliest start is unknown
// and sorts before every dated start.
type ObservationWindow struct {
	From *time.Time
	At   time.Time
}

// ExistingObservation is the stored observation state that settlement compares
// an incoming candidate against. ObservedAt == nil means unobserved.
type ExistingObservation struct {
	ObservedFrom   *time.Time
	ObservedAt     *time.Time
	CurrentThrough *time.Time
	FromReport     bool
	Kind           observation.Kind
	Coverage       observation.Coverage
	Source         ObservationSource
	InventoryID    *extid.Payload
}

// CandidateObservation is the incoming observation being settled.
type CandidateObservation struct {
	ObservedFrom   *time.Time
	ObservedAt     time.Time
	CurrentThrough *time.Time
	FromReport     bool
	Kind           observation.Kind
	Coverage       observation.Coverage
	Source         ObservationSource
	InventoryID    *extid.Payload
}

// SettleOptions carries transaction-level context for ShouldReplaceObservation.
type SettleOptions struct {
	// WrittenInto is the inventory version being published by a versioned
	// refresh (PublishInventoryVersion); nil for all other writes.
	WrittenInto *InventoryVersion

	// FindBelowAt is the start time of a versioned child refresh that found
	// at least one non-absent entry under the target ancestor; nil otherwise.
	FindBelowAt *time.Time
}

// CompareObservationWindow orders two observation windows with their
// coverages: later From wins (nil sorts strictly before every dated start),
// then full coverage beats truncated, then later At wins. Every instant is
// compared at microsecond precision (Instant).
func CompareObservationWindow(a ObservationWindow, aCoverage observation.Coverage, b ObservationWindow, bCoverage observation.Coverage) TimeComparison {
	if cmp := compareObservedFrom(a.From, b.From); cmp != TimeEqual {
		return cmp
	}
	switch {
	case aCoverage == observation.CoverageFull && bCoverage == observation.CoverageTruncated:
		return TimeLater
	case aCoverage == observation.CoverageTruncated && bCoverage == observation.CoverageFull:
		return TimeEarlier
	}
	aAt, bAt := Instant(a.At), Instant(b.At)
	return CompareTimes(&aAt, &bAt)
}

// ShouldReplaceObservation reports whether candidate replaces existing under
// Varve's observation settlement rules:
//
//  1. An unobserved path (existing.ObservedAt == nil) is always replaced.
//  2. Same-inventory version restatement: when opts.WrittenInto names the
//     same inventory as existing.InventoryID, candidate replaces existing.
//  3. Versioned find-below guard: when opts.FindBelowAt is later than
//     existing's effective end time (CurrentThrough(ObservedAt, FromReport)),
//     existing is a non-folder kind and candidate is a folder kind, candidate
//     replaces existing.
//  4. Window comparison (CompareObservationWindow) on each observation's
//     effective window (using CurrentThrough for store reports): later
//     ObservedFrom wins (nil sorts strictly before any dated start), then full
//     coverage beats truncated, then later effective end wins; on a complete
//     tie, live beats inventory and otherwise candidate replaces existing.
func ShouldReplaceObservation(existing ExistingObservation, candidate CandidateObservation, opts SettleOptions) bool {
	if existing.ObservedAt == nil {
		return true
	}
	if opts.WrittenInto != nil && existing.InventoryID != nil && *existing.InventoryID == opts.WrittenInto.InventoryID {
		return true
	}
	existWindow := effectiveObservationWindow(existing.ObservedFrom, *existing.ObservedAt, existing.FromReport, existing.CurrentThrough)
	if opts.FindBelowAt != nil && existing.Kind != "" && !isFolderKind(existing.Kind) && isFolderKind(candidate.Kind) &&
		CompareTimes(datedInstantPtr(opts.FindBelowAt), &existWindow.At) == TimeLater {
		return true
	}

	candWindow := effectiveObservationWindow(candidate.ObservedFrom, candidate.ObservedAt, candidate.FromReport, candidate.CurrentThrough)
	switch CompareObservationWindow(candWindow, candidate.Coverage, existWindow, existing.Coverage) {
	case TimeLater:
		return true
	case TimeEarlier:
		return false
	}
	if existing.Source == ObservationSourceLive && candidate.Source == ObservationSourceInventory {
		return false
	}
	return true
}

// effectiveObservationWindow returns the comparison window for an observation.
// When currentThrough is populated (non-nil and non-zero), it is used directly
// as the effective end time; otherwise it falls back to
// ComputeCurrentThrough(at, fromReport). For a store's own report (fromReport),
// any ObservedFrom later than that effective end is capped at it so a report
// never outranks evidence newer than its current_through time.
func effectiveObservationWindow(from *time.Time, at time.Time, fromReport bool, currentThrough *time.Time) ObservationWindow {
	var effectiveAt time.Time
	if currentThrough != nil && !currentThrough.IsZero() {
		effectiveAt = Instant(*currentThrough)
	} else {
		effectiveAt = Instant(ComputeCurrentThrough(at, fromReport))
	}
	effectiveFrom := datedInstantPtr(from)
	if fromReport && effectiveFrom != nil && effectiveFrom.After(effectiveAt) {
		capped := effectiveAt
		effectiveFrom = &capped
	}
	return ObservationWindow{From: effectiveFrom, At: effectiveAt}
}

// RegistrationObservationReplaces reports whether a first-observation
// publication (PublishRegistrationObservation or PublishPassedOverObservation)
// carrying candidate may write over existing. An unobserved path is always
// written. An already observed path is kept when replace is false, and settled
// by ShouldReplaceObservation when replace is true.
func RegistrationObservationReplaces(existing ExistingObservation, candidate CandidateObservation, replace bool) bool {
	if existing.ObservedAt == nil {
		return true
	}
	if !replace {
		return false
	}
	return ShouldReplaceObservation(existing, candidate, SettleOptions{})
}

func compareObservedFrom(a, b *time.Time) TimeComparison {
	aNorm, bNorm := datedInstantPtr(a), datedInstantPtr(b)
	switch {
	case aNorm == nil && bNorm == nil:
		return TimeEqual
	case aNorm == nil:
		return TimeEarlier
	case bNorm == nil:
		return TimeLater
	default:
		return CompareTimes(aNorm, bNorm)
	}
}

func datedInstantPtr(at *time.Time) *time.Time {
	if at == nil || at.IsZero() {
		return nil
	}
	return InstantPtr(at)
}

func isFolderKind(kind observation.Kind) bool {
	switch kind {
	case observation.KindDirectory, observation.KindPrefix, observation.KindObjectAndPrefix:
		return true
	}
	return false
}
