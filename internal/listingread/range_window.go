// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"slices"
	"strings"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// keyRange is a half-open byte-key interval [start, end). A nil end is
// unbounded above (+infinity).
type keyRange struct {
	start []byte
	end   []byte
}

// observationRangeWindow is the honest time window [from, at] of all
// surviving ranges in metadata (and the base listing [baseStart, baseEnd]
// where any part of path's domain was not replaced by RefreshedRanges) that
// contribute to path. A nil from means at least one contributing range had
// no recorded start time, which sorts oldest. ok is false when no range
// (neither refreshed nor base) supplies a valid end time.
func observationRangeWindow(
	storageType extid.Type,
	metadata reader.Metadata,
	baseStart, baseEnd *time.Time,
	path string,
	kind observation.Kind,
) (from *time.Time, at time.Time, ok bool) {
	domain := pathDomain(storageType, path, kind)

	if scope := scopeKey(metadata); len(scope) > 0 {
		domain = clipToRange(domain, prefixRange(scope))
	}

	if storageType == extid.Filesystem {
		for _, folder := range ownOutputFolders(metadata) {
			name := strings.TrimSuffix(folder, "/")
			domain = subtractRange(domain, exactRange([]byte(name)))
			domain = subtractRange(domain, prefixRange([]byte(folder)))
		}
	}

	if len(domain) == 0 {
		return nil, time.Time{}, false
	}

	remainder := slices.Clone(domain)
	var acc windowAccumulator
	for _, refreshed := range metadata.RefreshedRanges {
		rr, valid := refreshedKeyRange(refreshed)
		if !valid || !overlapsAny(domain, rr) {
			continue
		}
		remainder = subtractRange(remainder, rr)
		acc.add(refreshed.ListingStartedAt, refreshed.ListingFinishedAt)
	}

	if len(remainder) > 0 {
		effectiveStart, effectiveEnd := baseStart, baseEnd
		if metadata.Coverage != nil {
			if effectiveStart == nil {
				effectiveStart = metadata.Coverage.ListingStartedAt
			}
			if effectiveEnd == nil {
				effectiveEnd = metadata.Coverage.ListingFinishedAt
			}
		}
		acc.add(instantOrZero(effectiveStart), instantOrZero(effectiveEnd))
	}

	return acc.finish()
}

// windowAccumulator folds the [start, end] instants of contributing ranges
// into the tightest honest envelope [minStart, maxEnd].
type windowAccumulator struct {
	minStart     time.Time
	maxEnd       time.Time
	unknownStart bool
}

func (acc *windowAccumulator) add(start, end time.Time) {
	start = storage.Instant(start)
	end = storage.Instant(end)
	if start.IsZero() {
		acc.unknownStart = true
	} else if acc.minStart.IsZero() || start.Before(acc.minStart) {
		acc.minStart = start
	}
	if !end.IsZero() && (acc.maxEnd.IsZero() || end.After(acc.maxEnd)) {
		acc.maxEnd = end
	}
}

func (acc windowAccumulator) finish() (from *time.Time, at time.Time, ok bool) {
	if acc.maxEnd.IsZero() {
		return nil, time.Time{}, false
	}
	if acc.unknownStart || acc.minStart.IsZero() {
		return nil, acc.maxEnd, true
	}
	return new(acc.minStart), acc.maxEnd, true
}

func instantOrZero(at *time.Time) time.Time {
	if at == nil {
		return time.Time{}
	}
	return storage.Instant(*at)
}

// pathDomain is the sorted, disjoint key ranges whose rows contribute to
// path on storageType.
func pathDomain(storageType extid.Type, path string, kind observation.Kind) []keyRange {
	if path == "" {
		return []keyRange{{}}
	}
	if storageType == extid.Bucket {
		if strings.HasSuffix(path, "/") {
			return []keyRange{prefixRange([]byte(path))}
		}
		return []keyRange{exactRange([]byte(path))}
	}

	exact := exactRange([]byte(path))
	switch kind {
	case observation.KindFile, observation.KindSymlink, observation.KindOther:
		return []keyRange{exact}
	default:
		return []keyRange{exact, prefixRange([]byte(directoryKey(path)))}
	}
}

// exactRange is the half-open interval containing only key: [key, key+"\x00").
func exactRange(key []byte) keyRange {
	end := make([]byte, len(key)+1)
	copy(end, key)
	return keyRange{start: bytes.Clone(key), end: end}
}

// prefixRange is the half-open interval containing every key that begins
// with prefix: [prefix, prefixEnd(prefix)).
func prefixRange(prefix []byte) keyRange {
	return keyRange{start: bytes.Clone(prefix), end: prefixEnd(prefix)}
}

// prefixEnd is the smallest byte slice strictly greater than every byte
// slice beginning with prefix, or nil (unbounded) when prefix is empty or
// consists solely of 0xff bytes.
func prefixEnd(prefix []byte) []byte {
	for i := len(prefix) - 1; i >= 0; i-- {
		if prefix[i] < 0xff {
			end := make([]byte, i+1)
			copy(end, prefix[:i+1])
			end[i]++
			return end
		}
	}
	return nil
}

// refreshedKeyRange converts r into a non-empty keyRange. A nil or empty
// EndKey is treated as unbounded above.
func refreshedKeyRange(r reader.RefreshedRange) (keyRange, bool) {
	end := r.EndKey
	if len(end) == 0 {
		end = nil
	}
	if compareStartToEnd(r.StartKey, end) >= 0 {
		return keyRange{}, false
	}
	return keyRange{start: r.StartKey, end: end}, true
}

func compareEnd(a, b []byte) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	default:
		return bytes.Compare(a, b)
	}
}

func compareStartToEnd(start, end []byte) int {
	if end == nil {
		return -1
	}
	return bytes.Compare(start, end)
}

func intersectRange(a, b keyRange) (keyRange, bool) {
	start := a.start
	if bytes.Compare(b.start, start) > 0 {
		start = b.start
	}
	end := a.end
	if compareEnd(b.end, end) < 0 {
		end = b.end
	}
	if compareStartToEnd(start, end) >= 0 {
		return keyRange{}, false
	}
	return keyRange{start: start, end: end}, true
}

func clipToRange(spans []keyRange, clip keyRange) []keyRange {
	var clipped []keyRange
	for _, span := range spans {
		if inter, ok := intersectRange(span, clip); ok {
			clipped = append(clipped, inter)
		}
	}
	return clipped
}

func overlapsAny(spans []keyRange, target keyRange) bool {
	for _, span := range spans {
		if _, ok := intersectRange(span, target); ok {
			return true
		}
	}
	return false
}

func subtractRange(spans []keyRange, cut keyRange) []keyRange {
	if len(spans) == 0 {
		return nil
	}
	remaining := make([]keyRange, 0, len(spans))
	for _, span := range spans {
		if compareStartToEnd(span.start, cut.end) >= 0 || compareStartToEnd(cut.start, span.end) >= 0 {
			remaining = append(remaining, span)
			continue
		}
		if bytes.Compare(span.start, cut.start) < 0 {
			remaining = append(remaining, keyRange{start: span.start, end: cut.start})
		}
		if compareEnd(cut.end, span.end) < 0 {
			remaining = append(remaining, keyRange{start: cut.end, end: span.end})
		}
	}
	return remaining
}
