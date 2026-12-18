// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/varveio/swath/objfile"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathsummary"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// summaryRowLimit is the most distinct entries a summary reads under its
// path, counted as PATH_PATTERNS_TIME_LIMIT counts them. At one more the first
// pass stops, before the recount, with PATH_PATTERNS_READ_LIMIT. On generated
// listings of ten times as many keys the engine's first pass took 3.2 to 3.5
// seconds and both passes 17 to 20, growing linearly; at this limit a summary
// reads for a few seconds at most, well inside getPathPatterns's 30, which
// still decides below it. It is a variable so that a test of a whole
// backend can lower it before opening one.
var summaryRowLimit int64 = 1_000_000

// summaryRowsExceeded is PATH_PATTERNS_READ_LIMIT for a read that had read
// entries, more than limit; entries is a lower bound of those under the
// path.
func summaryRowsExceeded(entries, limit int64) error {
	message := fmt.Sprintf("the path holds more than %d entries, the most a summary reads; summarize a narrower folder or prefix", limit)
	return apierr.New(apierr.CodePathPatternsReadLimit, message, map[string]any{"entries_read": entries, "limit_entries": limit})
}

// recordedRowsExceeded is PATH_PATTERNS_READ_LIMIT for a summary of a path
// under which the record counts files, more than limit. Each file is an
// entry, so the summary is refused before the listing is opened, having read
// none.
func recordedRowsExceeded(files, limit int64) error {
	message := fmt.Sprintf("the inventory records %d files under the path, more than the %d entries a summary reads; summarize a narrower folder or prefix", files, limit)
	return apierr.New(apierr.CodePathPatternsReadLimit, message, map[string]any{"entries_read": int64(0), "limit_entries": limit, "file_count": files})
}

// rowLimited returns the PATH_PATTERNS_READ_LIMIT that err carries, which a pattern
// read answers as it is.
func rowLimited(err error) (*apierr.Error, bool) {
	var refusal *apierr.Error
	return refusal, errors.As(err, &refusal) && refusal.Code() == apierr.CodePathPatternsReadLimit
}

// largeFirstPassShare is the share of the time left to a read with no
// limit on entries (LargeBucketPatterns) that its first pass may take: the
// recount reads the same entries again and weighs each against the rules,
// which on generated listings took about four times the first pass, so
// a first pass stopped at a sixth leaves the recount the rest.
const largeFirstPassShare = 6

// stopCheckRows is how many entries the first pass of a read with no
// limit on entries reads between two looks at the time, within a batch.
const stopCheckRows = 4096

// errPatternsCut ends a pass of a read at the entries its first pass read
// before it stopped.
var errPatternsCut = errors.New("summary read stopped at its share of the time")

// BucketPatterns replays the same leased listing for discovery and exact
// recount. recorded is the files the inventory's record counts under path,
// 0 where it counts none there; more than the summary reads is refused
// before the listing is opened. It reads the version handle names alone:
// where that version is gone, it refuses with storage.ErrInventoryMoved.
func (source *listingSource) BucketPatterns(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, handle storage.InventoryHandleRecord, path string, recorded int64) (pathsummary.Summary, error) {
	if recorded > source.summaryRows {
		return pathsummary.Summary{}, recordedRowsExceeded(recorded, source.summaryRows)
	}
	summary, _, err := source.bucketPatterns(ctx, bucket, id, handle, path, source.summaryRows, false)
	return summary, err
}

// LargeBucketPatterns is BucketPatterns with no limit on the entries read
// (storage.PatternsRequest.ReadLarge). Where ctx has a deadline, the first
// pass stops once a largeFirstPassShare of the time left when the listing
// is open is spent, before an entry that remains, and the recount reads
// the entries it read, the first in key order: stopped says so, and the
// summary is of those entries alone.
func (source *listingSource) LargeBucketPatterns(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, handle storage.InventoryHandleRecord, path string) (summary pathsummary.Summary, stopped bool, err error) {
	return source.bucketPatterns(ctx, bucket, id, handle, path, math.MaxInt64, true)
}

// BucketFiles counts the objects at or under path in the listing handle
// names from where their keys lie (datasetPrefixRows), reading no object:
// one plan of the prefix's key span, which decodes at most the key pages
// at its two ends. It is nil where the listing does not place them. It
// counts the version handle names alone: where that version is gone, it
// refuses with storage.ErrInventoryMoved.
func (source *listingSource) BucketFiles(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, handle storage.InventoryHandleRecord, path string) (*int64, error) {
	lease, err := source.inventories.acquire(ctx, recordInventorySource(bucket), id, handle)
	if err != nil {
		return nil, usageCause(inventoryListingRefusal(id, handle, err))
	}
	defer lease.release()
	if lease.handle.ManifestSHA256 != handle.ManifestSHA256 {
		return nil, storage.ErrInventoryMoved
	}

	counts, err := datasetPrefixRows(lease.listing.dataset)(ctx, [][]byte{[]byte(path)})
	switch {
	case errors.Is(err, errRowsNotPlaced):
		return nil, nil
	case err != nil:
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, usageCause(inventoryListingRefusal(id, handle, err))
	}
	return &counts[0], nil
}

// bucketPatterns reads the patterns of path from the listing handle names,
// refusing with PATH_PATTERNS_READ_LIMIT past limit entries. With early,
// its first pass may stop (patternScan): stopped says so.
func (source *listingSource) bucketPatterns(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, handle storage.InventoryHandleRecord, path string, limit int64, early bool) (summary pathsummary.Summary, stopped bool, err error) {
	listing, err := source.openUsageListing(ctx, recordInventorySource(bucket), id, handle, false)
	if err != nil {
		return pathsummary.Summary{}, false, usageCause(err)
	}
	defer listing.close()
	if listing.version != handle.ManifestSHA256 {
		return pathsummary.Summary{}, false, storage.ErrInventoryMoved
	}
	if err := storage.CheckInventoryScope(id, handle, path); err != nil {
		return pathsummary.Summary{}, false, err
	}

	scan := patternScan{objects: listing.run.Objects, path: path, limit: limit}
	if deadline, ok := ctx.Deadline(); ok && early {
		now := time.Now()
		stopAt := now.Add(deadline.Sub(now) / largeFirstPassShare)
		scan.past = func() bool { return time.Now().After(stopAt) }
	}
	result, err := pathsummary.Compute(ctx, scan.reader(ctx))
	if err != nil {
		// The context's end, a *pathsummary.Stopped among them, is itself;
		// a failure of the read keeps its identity though the context
		// ended as it returned.
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return pathsummary.Summary{}, false, err
		}
		if refusal, limited := rowLimited(err); limited {
			return pathsummary.Summary{}, false, refusal
		}
		if refusedUsage(err) {
			source.inventories.evict(id, listing.opened)
		}
		return pathsummary.Summary{}, false, usageCause(err)
	}
	return result, scan.stopped(), nil
}

// batchScanner scans the objects under a prefix in batches, in the order
// of their keys (usage.Scanner).
type batchScanner interface {
	ScanBatches(ctx context.Context, prefix []byte, workers int, fn func(usage.Batch) error) error
}

// patternScan is the scan of the objects under path that pathsummary.Compute
// replays, in one lane, refusing with PATH_PATTERNS_READ_LIMIT past limit
// entries. Where past is set, the first pass looks at it before the first
// entry of each batch and every stopCheckRows entries, once it has read
// one, and stops where it reports true, before an entry that remains: the
// passes after it read the entries it read and no batch past them. It
// stops at once when its context ends.
type patternScan struct {
	objects batchScanner
	path    string
	limit   int64
	past    func() bool

	pass int
	cut  int64 // the entries every pass reads, once the first stopped; 0 until then
}

// stopped reports whether the first pass stopped before the last entry.
func (scan *patternScan) stopped() bool {
	return scan.cut > 0
}

// reader is the scan as pathsummary.Compute replays it, under ctx.
func (scan *patternScan) reader(ctx context.Context) pathsummary.Scan {
	readCtx := objfile.WithCacheMode(ctx, objfile.CacheBypass)
	return func(emit func(string, int64) error) error {
		scan.pass++
		first := scan.pass == 1
		var entries int64
		err := scan.objects.ScanBatches(readCtx, []byte(scan.path), 1, func(batch usage.Batch) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			for i := 0; i < batch.Len(); i++ {
				if first && scan.past != nil && entries > 0 && i%stopCheckRows == 0 && scan.past() {
					scan.cut = entries
					return errPatternsCut
				}
				if entries++; entries > scan.limit {
					return summaryRowsExceeded(entries, scan.limit)
				}
				key, ok := strings.CutPrefix(string(batch.Key(i)), scan.path)
				if !ok {
					return usage.ErrInvalidObject
				}
				if err := emit(key, batch.Size(i)); err != nil {
					return err
				}
				if !first && entries == scan.cut {
					return errPatternsCut
				}
			}
			return nil
		})
		if errors.Is(err, errPatternsCut) {
			return nil
		}
		return err
	}
}
