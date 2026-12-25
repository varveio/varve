// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// OpenLiveBucket opens the live observer of the Bucket id that binding names,
// for a client that reads the Bucket itself
// (api/v1/spec/api/schemas/Storage.md#reader). It is the observer of a server's
// live refresh, and an io.Closer.
//
// It reads with the credentials of this process's environment, or none when
// binding.Anonymous. An S3 directory bucket is STORAGE_NOT_LISTABLE before the
// provider is asked anything. version is the producer version its observations
// name.
func OpenLiveBucket(ctx context.Context, id extid.StorageID, binding storage.BucketRefreshBinding, version string) (observation.MultiSource, error) {
	observer, err := newRefreshObserverResolver(version, nil, resolverOptions{}).bindBucket(ctx, id, binding)
	if err != nil {
		return nil, err
	}
	return observer, nil
}
