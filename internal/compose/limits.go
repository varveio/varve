// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package compose

import (
	"context"

	seekparquet "github.com/varveio/seekparquet/go"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// DefaultInventoriesDir is the directory name under ListingHome where managed
// and received inventories are kept when Config.InventoriesDir is empty.
const DefaultInventoriesDir = "inventories"

// BoundedUsageLimits bounds usage reports read from a listing and level sorts
// by anything other than name, for servers shared across concurrent readers
// (Varve's read-only server and Varve Cloud): 5,000,000 rows (about a second
// and a half from a local disk) and 40,000 folders (about 100 MB held for one
// report, and 40,000 entries for a non-name sort).
var BoundedUsageLimits = explore.UsageLimits{Rows: 5_000_000, Folders: 40_000}

// ReadOnlyDatasets bounds the dataset caches kept by Varve's read-only server
// for each opened inventory. Structural limits keep the reader's defaults;
// cache bounds never refuse a read and instead reload past the cache cap.
var ReadOnlyDatasets = listingread.DatasetReads{
	Limits: seekparquet.Limits{
		OffsetIndexMemory:    32 << 20,
		PageIndexCacheMemory: 16 << 20,
	},
}

// RefuseLive returns a Bucket live-open hook (listingread.Options.OpenLive)
// that refuses every live Bucket open with err.
func RefuseLive(err error) func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
	return func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return nil, err
	}
}

// RefuseLiveResolver wraps resolver so that live source resolution (Resolve)
// refuses every call with err while inventory-backed reads and listing checks
// pass through unchanged.
func RefuseLiveResolver(resolver storage.RefreshResolver, err error) storage.RefreshResolver {
	return refuseLiveResolver{RefreshResolver: resolver, err: err}
}

type refuseLiveResolver struct {
	storage.RefreshResolver
	err error
}

func (r refuseLiveResolver) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	return nil, r.err
}
