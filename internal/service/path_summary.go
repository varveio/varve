// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/varveio/swath/objfile"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathsummary"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// summaryRowLimit is the most distinct entries a summary reads under its
// path, counted as FILE_PATTERNS_TIME_LIMIT counts them. At one more the first
// pass stops, before the recount, with FILE_PATTERNS_ROW_LIMIT. On generated
// listings of ten times as many keys the engine's first pass took 3.2 to 3.5
// seconds and both passes 17 to 20, growing linearly; at this limit a summary
// reads for a few seconds at most, well inside getFilePatterns's 30, which
// still decides below it.
const summaryRowLimit = 1_000_000

// summaryRowsExceeded is FILE_PATTERNS_ROW_LIMIT for a read that had read
// entries, more than limit; entries is a lower bound of those under the
// path.
func summaryRowsExceeded(entries, limit int64) error {
	message := fmt.Sprintf("the path holds more than %d entries, the most a summary reads; summarize a narrower folder or prefix", limit)
	return apierr.New(apierr.CodeFilePatternsRowLimit, message, map[string]any{"entries_read": entries, "limit_rows": limit})
}

// recordedRowsExceeded is FILE_PATTERNS_ROW_LIMIT for a summary of a path
// under which the record counts files, more than limit. Each file is an
// entry, so the summary is refused before the listing is opened, having read
// none.
func recordedRowsExceeded(files, limit int64) error {
	message := fmt.Sprintf("the inventory records %d files under the path, more than the %d entries a summary reads; summarize a narrower folder or prefix", files, limit)
	return apierr.New(apierr.CodeFilePatternsRowLimit, message, map[string]any{"entries_read": int64(0), "limit_rows": limit, "file_count": files})
}

// rowLimited returns the FILE_PATTERNS_ROW_LIMIT that err carries, which a layout
// read answers as it is.
func rowLimited(err error) (*apierr.Error, bool) {
	var refusal *apierr.Error
	return refusal, errors.As(err, &refusal) && refusal.Code() == apierr.CodeFilePatternsRowLimit
}

// BucketLayouts replays the same leased listing for discovery and exact
// recount. recorded is the files the inventory's record counts under path,
// 0 where it counts none there; more than the summary reads is refused
// before the listing is opened.
func (source *listingSource) BucketLayouts(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, handle storage.InventoryHandleRecord, path string, recorded int64) (pathsummary.Summary, error) {
	if recorded > source.summaryRows {
		return pathsummary.Summary{}, recordedRowsExceeded(recorded, source.summaryRows)
	}
	listing, err := source.openUsageListing(ctx, recordInventorySource(bucket), id, handle, false)
	if err != nil {
		return pathsummary.Summary{}, usageCause(err)
	}
	defer listing.close()
	if err := storage.CheckInventoryScope(id, handle, path); err != nil {
		return pathsummary.Summary{}, err
	}

	readCtx := objfile.WithCacheMode(ctx, objfile.CacheBypass)
	result, err := pathsummary.Compute(ctx, func(emit func(string, int64) error) error {
		var entries int64
		return listing.run.Objects.ScanBatches(readCtx, []byte(path), 1, func(batch usage.Batch) error {
			for i := 0; i < batch.Len(); i++ {
				if entries++; entries > source.summaryRows {
					return summaryRowsExceeded(entries, source.summaryRows)
				}
				key, ok := strings.CutPrefix(string(batch.Key(i)), path)
				if !ok {
					return usage.ErrInvalidObject
				}
				if err := emit(key, batch.Size(i)); err != nil {
					return err
				}
			}
			return nil
		})
	})
	if err != nil {
		// The context's end, a *pathsummary.Stopped among them, is itself;
		// a failure of the read keeps its identity though the context
		// ended as it returned.
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return pathsummary.Summary{}, err
		}
		if refusal, limited := rowLimited(err); limited {
			return pathsummary.Summary{}, refusal
		}
		if refusedUsage(err) {
			source.inventories.evict(id, listing.opened)
		}
		return pathsummary.Summary{}, usageCause(err)
	}
	return result, nil
}
