// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"
	"time"

	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/observation"
)

func (refresh *refreshPlans) results(startedAt, observedAt time.Time, version string) []observation.TargetResult {
	tallied := refresh.tallied()
	results := make([]observation.TargetResult, len(refresh.plans))
	for index, plan := range refresh.plans {
		var stats *observation.Stats
		if plan.meaningful && plan.kind == observation.KindDirectory {
			stats = plan.coverage.stats(tallied[plan.key])
		}

		result := observation.Result{
			Kind:            plan.kind,
			Coverage:        observation.CoverageFull,
			Consistency:     observation.ConsistencyBestEffort,
			Exact:           plan.exact,
			StartedAt:       startedAt,
			ObservedAt:      observedAt,
			Producer:        "varve",
			ProducerVersion: version,
			Stats:           stats,
			Exclusions:      plan.coverage.exclusions,
		}
		if plan.coverage.truncated {
			result.Coverage = observation.CoverageTruncated
			if refresh.reachedEnd && plan.coverage.unread > 0 && !plan.coverage.otherShortfall {
				result.UnreadEntriesOnly = &plan.coverage.unread
			}
		}
		unwalked := index > 0 && refresh.tally != nil && plan.meaningful && plan.kind != observation.KindAbsent && !plan.walked
		results[index] = observation.TargetResult{Path: plan.path, Result: result, Meaningful: plan.meaningful, Blocked: plan.blocked, Unwalked: unwalked}
	}

	return results
}

// tallied is the walk's totals of each directory plan it summed, by the
// plan's key; it is empty when no walk started.
func (refresh *refreshPlans) tallied() map[string]du.Totals {
	if refresh.tally == nil {
		return nil
	}

	tallied := make(map[string]du.Totals)
	for _, totals := range refresh.tally.Result() {
		tallied[totals.Prefix] = totals
	}
	return tallied
}

// exclude counts why a place was not read by its listing class. A
// symbolic link on the way to a looked-up path is counted as one; the
// walk never meets one there, since it does not follow it.
func (coverage *planCoverage) exclude(reason error, lookup bool) {
	if reason == errInventoryOtherDevice && !lookup {
		coverage.exclusions.NestedMount++
		return
	}

	coverage.truncated = true
	switch {
	case errors.Is(reason, listing.ErrAuth):
		coverage.exclusions.PermissionDenied++
		coverage.unread++
	case errors.Is(reason, listing.ErrOtherDevice), errors.Is(reason, errInventoryUnresolved):
		coverage.exclusions.IOError++
		coverage.otherShortfall = true
	case lookup && errors.Is(reason, listing.ErrNotDirectory):
		coverage.exclusions.Symlink++
		coverage.otherShortfall = true
	default:
		coverage.exclusions.IOError++
		coverage.unread++
	}
}

// deviceStop gives the reason a directory not known to be on the root's device cannot be entered.
func deviceStop(device, rootDevice *uint64) error {
	if device == nil || rootDevice == nil {
		return errInventoryUnresolved
	}
	return errInventoryOtherDevice
}

// stats is a directory plan's figures from its du totals: its files, their
// space on disk with directories' own blocks, and the newest file's time,
// unknown when a counted file has none. Its symbolic links count as
// diagnostics. An entry the tally could not count, for want of its space on
// disk or its identity, truncates the plan as an unreadable file does, so
// every figure stays a lower bound; one without its space on disk is also
// an unmeasured entry, whatever the coverage.
func (coverage *planCoverage) stats(totals du.Totals) *observation.Stats {
	coverage.exclusions.Symlink += totals.Symlinks
	if uncounted := totals.AllocatedMissing + totals.Unidentified; uncounted > 0 {
		coverage.truncated = true
		coverage.exclusions.IOError += uncounted
		coverage.unread += uncounted
	}

	stats := observation.Stats{Count: totals.Files, Bytes: totals.Allocated, UnsizedFiles: min(totals.SizeMissing, totals.Files), UnmeasuredEntries: totals.AllocatedMissing}
	stats.SizeBytes = observation.Known(totals.Size, stats.Count-stats.UnsizedFiles, stats.UnsizedFiles)
	if totals.Newest != nil && totals.NewestMissing == 0 {
		modifiedAt := totals.Newest.UTC()
		stats.ModifiedAt = &modifiedAt
	}
	return &stats
}

// listingClass reports whether err is one of swath's listing error classes
// for a place it could not read.
func listingClass(err error) bool {
	for _, class := range []error{listing.ErrNotFound, listing.ErrNotDirectory, listing.ErrOtherDevice, listing.ErrAuth, listing.ErrUnsupported, listing.ErrUnavailable} {
		if errors.Is(err, class) {
			return true
		}
	}

	return false
}
