// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"log/slog"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// logVersion records, at Debug, how one refresh's read was settled into a
// version of the inventory in use, prepared, which is nil for a read
// written into none: how many registered paths above the read were
// settled from their saved figures and how many were measured again from
// the new version's rows, whether the inventory's totals were summed again
// from every row (totalsSummed), whether the figures the version did not
// touch are carried to it, and how long the settlement took. It records
// no path, key, location or error text, and a nil browser or logger
// records nothing.
func (browser *inventoryBrowser) logVersion(ctx context.Context, prepared *storage.InventoryVersionUpdate, totalsSummed bool, duration time.Duration) {
	if browser == nil || browser.logger == nil || !browser.logger.Enabled(ctx, slog.LevelDebug) {
		return
	}
	if prepared == nil {
		browser.logger.LogAttrs(ctx, slog.LevelDebug, "Inventory version",
			slog.String("outcome", "not_written"),
			slog.Float64("duration_ms", milliseconds(duration)),
		)
		return
	}

	var settled, measured int
	for _, ancestor := range prepared.Ancestors {
		if ancestor.FromSaved {
			settled++
		} else {
			measured++
		}
	}
	totals := "settled"
	if totalsSummed {
		totals = "summed"
	}

	browser.logger.LogAttrs(ctx, slog.LevelDebug, "Inventory version",
		slog.String("outcome", "prepared"),
		slog.Int("parents_settled", settled),
		slog.Int("parents_measured", measured),
		slog.String("totals", totals),
		slog.Bool("carries_others", prepared.KeepsOthers),
		slog.Float64("duration_ms", milliseconds(duration)),
	)
}

// logPatchDeclined logs a fixed reason word when a client's refresh patch is
// declined and observations alone are published. It logs no path or error text.
func (browser *inventoryBrowser) logPatchDeclined(ctx context.Context, reason string) {
	if browser == nil || browser.logger == nil || !browser.logger.Enabled(ctx, slog.LevelInfo) {
		return
	}
	browser.logger.LogAttrs(ctx, slog.LevelInfo, "Refresh patch declined",
		slog.String("reason", reason),
	)
}
