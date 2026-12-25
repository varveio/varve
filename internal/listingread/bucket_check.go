// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// bucketCheckLimit is the longest a check of a Bucket waits, retries
// included.
const bucketCheckLimit = 5 * time.Second

// CheckBucket asks bucket's provider for one short page of its root, as a
// live listing does, and says whether it answered. The error is for a check that says
// nothing about the Bucket.
func (source *liveReads) CheckBucket(ctx context.Context, bucket storage.BucketRecord) (storage.BucketCheck, error) {
	return checkBucket(ctx, bucket, source.openLive)
}

// CheckLiveBucket is CheckBucket for a client that reads the Bucket itself,
// with the credentials of this process's environment.
func CheckLiveBucket(ctx context.Context, bucket storage.BucketRecord) (storage.BucketCheck, error) {
	return checkBucket(ctx, bucket, func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error) {
		return swathsource.Open(ctx, swathsource.Request{Bucket: &bucket, Anonymous: anonymous})
	})
}

func checkBucket(ctx context.Context, bucket storage.BucketRecord, open func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error)) (storage.BucketCheck, error) {
	if !bucket.Provider.Known() || bucket.UnreadSettings || storage.IsDirectoryBucket(bucket.Provider, bucket.Name) {
		return storage.BucketCheck{Reason: storage.ReasonNotListable}, nil
	}

	limited, cancel := context.WithTimeout(ctx, bucketCheckLimit)
	defer cancel()
	lister, err := open(limited, bucket, bucket.Anonymous)
	if err != nil {
		err = unloadableCredentials(bucket.Provider, err)
	} else {
		defer func() { _ = lister.Close() }()
		_, err = lister.Page(limited, listing.PageRequest{Limit: 1})
	}

	var unreachable *storage.BucketUnreachableError
	switch {
	case err == nil:
		return storage.BucketCheck{}, nil
	case ctx.Err() != nil:
		return storage.BucketCheck{}, ctx.Err()
	case limited.Err() != nil:
		return storage.BucketCheck{Reason: "network"}, nil
	case notListable(err):
		return storage.BucketCheck{Reason: storage.ReasonNotListable}, nil
	case !errors.As(err, &unreachable):
		if unreachable = bucketUnreachable(bucket.Provider, true, err); unreachable == nil {
			return storage.BucketCheck{}, apierr.Wrap(apierr.CodeUnavailable, "the Bucket could not be checked", nil, err)
		}
	}

	check := storage.BucketCheck{Reason: unreachable.Reason}
	if unreachable.Region != "" {
		check.Suggested = map[string]string{storage.OptionRegion: unreachable.Region}
	}
	return check, nil
}
