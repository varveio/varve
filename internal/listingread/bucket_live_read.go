// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader/listing"
	swath "github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// bucketCalls counts physical provider attempts, including retries.
type bucketCalls struct {
	count atomic.Int64
}

func (calls *bucketCalls) Begin(objfile.Request) func(objfile.RequestResult) {
	calls.count.Add(1)
	return nil
}

func (*bucketCalls) BatchPlanned(int64, int64, int64) {}
func (*bucketCalls) CacheHit(int64)                   {}

func (source *liveReads) openBucketRead(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID) (swathsource.Lister, error) {
	if !bucket.Provider.Known() || bucket.UnreadSettings {
		return nil, storage.ProviderNotListable(id, bucket.Provider)
	}
	if storage.IsDirectoryBucket(bucket.Provider, bucket.Name) {
		return nil, directoryBucketRefusal(id, bucket.Provider, bucket.Slug)
	}

	lister, err := source.openLive(ctx, bucket, bucket.Anonymous)
	if err != nil {
		return nil, liveChildrenError(ctx, id, bucket, unloadableCredentials(bucket.Provider, err))
	}
	return lister, nil
}

type bucketDescriber interface {
	Describe(context.Context) (swath.Description, error)
}

// PublicGCSLocation describes a transient GCS Bucket through the same unsigned
// provider binding used to list it. Public bindings ignore emulator endpoints.
func (source *liveReads) PublicGCSLocation(ctx context.Context, bucket storage.BucketRecord) (storage.BucketLocation, error) {
	lister, err := source.openLive(ctx, bucket, true)
	if err != nil {
		return storage.BucketLocation{}, err
	}
	defer lister.Close()
	reader, ok := lister.(bucketDescriber)
	if !ok {
		return storage.BucketLocation{}, nil
	}
	description, err := reader.Describe(ctx)
	return storage.BucketLocation{Region: &description.Location, LocationType: &description.LocationKind, DualRegions: description.ExtraLocations}, err
}

type liveBucketWalk struct {
	swathsource.Lister
	bucket storage.BucketRecord
	id     extid.StorageID
	budget time.Duration
	facts  explore.LiveRead
	counts storage.LiveProgress
}

// Walk counts and times the listing independently of final aggregation.
// It counts each batch without a lock, so it asks its lister for one
// batch at a time, whatever the request says
// (listing.WalkRequest.ConcurrentEmit).
func (walk *liveBucketWalk) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	calls := new(bucketCalls)
	listCtx, cancel := listingContext(objfile.WithObserver(ctx, calls), walk.budget)
	defer cancel()

	request.ConcurrentEmit = false

	var emitted error
	summary, err := walk.Lister.Walk(listCtx, request, func(batch listing.WalkBatch) error {
		for _, entry := range batch.Entries {
			if entry.Size != nil {
				walk.counts.Bytes += *entry.Size
			}
		}
		walk.counts.Entries += int64(len(batch.Entries))
		walk.counts.APICalls = new(calls.count.Load())
		storage.ReportLiveProgress(ctx, walk.counts)
		emitted = emit(batch)
		return emitted
	})
	walk.facts.Finished, walk.facts.Unread = storage.Instant(time.Now()), summary.Unread
	walk.facts.HierarchicalNamespace = swathsource.HierarchicalNamespace(summary.Namespace)
	walk.counts.APICalls = new(calls.count.Load())
	storage.ReportLiveProgress(ctx, walk.counts)
	switch {
	case emitted != nil:
		return summary, emitted
	case err != nil && budgetExpired(listCtx, ctx, walk.budget) && errors.Is(err, context.DeadlineExceeded):
		walk.facts.Stopped = true
		return summary, nil
	case err != nil:
		return summary, liveChildrenError(ctx, walk.id, walk.bucket, err)
	}
	return summary, nil
}

// LiveBucketUsage folds a live prefix listing through the usage engine.
func (source *liveReads) LiveBucketUsage(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, path string, input usage.Request, budget time.Duration) (usage.Result, explore.LiveRead, error) {
	lister, err := source.openBucketRead(ctx, bucket, id)
	if err != nil {
		return usage.Result{}, explore.LiveRead{}, err
	}
	defer lister.Close()

	if !storagepath.IsKeyPrefix(path) {
		found, err := lister.Lookup(ctx, []byte(path))
		if bucket.PublicEndpoint() && err == nil && found.State == listing.LookupUnknown {
			err = found.Reason
		}
		facts := explore.LiveRead{Finished: storage.Instant(time.Now())}
		if err != nil {
			return usage.Result{}, facts, liveChildrenError(ctx, id, bucket, err)
		}
		if exactBucketObject(found, path) {
			facts.Kind = new(explore.EntryKindObject)
			facts.ObjectClass = storageClass(found.Entry.StorageClass)
			facts.Entry = &explore.EntryExact{SizeBytes: found.Entry.Size, ModifiedAt: storage.InstantPtr(found.Entry.LastModified)}
		}
		return usage.Result{}, facts, nil
	}

	walk := &liveBucketWalk{Lister: lister, bucket: bucket, id: id, budget: budget, counts: storage.LiveProgress{Phase: "listing"}}
	input.Reference = time.Now().UTC()
	objects := usage.Walked(walk)
	if bucket.PublicEndpoint() {
		objects = usage.WalkedPublicBucket(walk)
	}
	result, err := usage.Compute(ctx, usage.Run{Objects: objects}, input)
	if path == "" || walk.counts.Entries > 0 {
		walk.facts.Kind = new(explore.EntryKindPrefix)
	}
	return result, walk.facts, err
}

// LiveBucketPatterns lists once and replays the same bounded set of names
// for discovery and recount. Neither pass persists storage rows.
func (source *liveReads) LiveBucketPatterns(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, path string, budget time.Duration) (pathshape.Summary, explore.LiveRead, error) {
	lister, err := source.openBucketRead(ctx, bucket, id)
	if err != nil {
		return pathshape.Summary{}, explore.LiveRead{}, err
	}
	defer lister.Close()

	walk := &liveBucketWalk{Lister: lister, bucket: bucket, id: id, budget: budget, counts: storage.LiveProgress{Phase: "listing"}}
	type row struct {
		key  string
		size int64
	}
	var rows []row
	_, err = walk.Walk(ctx, listing.WalkRequest{Prefix: []byte(path), Workers: 1}, func(batch listing.WalkBatch) error {
		for _, entry := range batch.Entries {
			if int64(len(rows)) == source.limits.summaryRowLimit() {
				return summaryRowsExceeded(source.limits.summaryRowLimit()+1, source.limits.summaryRowLimit())
			}
			key, ok := strings.CutPrefix(string(entry.Key), path)
			if !ok {
				return usage.ErrInvalidObject
			}
			size := int64(pathshape.UnknownLength)
			if entry.Size != nil {
				size = *entry.Size
			}
			rows = append(rows, row{key, size})
		}
		return nil
	})
	if err != nil {
		return pathshape.Summary{}, walk.facts, err
	}

	walk.counts.Phase = "finding patterns"
	storage.ReportLiveProgress(ctx, walk.counts)
	result, err := pathshape.Compute(ctx, func(emit func(string, int64) error) error {
		for _, row := range rows {
			if err := emit(row.key, row.size); err != nil {
				return err
			}
		}
		return nil
	})
	return result, walk.facts, err
}
