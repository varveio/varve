// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package compose

import (
	"context"
	"slices"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// LiveListingPolicy states which storage kinds a composition presents with
// live listing turned off when reading for exploration and refreshes.
type LiveListingPolicy struct {
	// Filesystems turns LiveListing off for every Filesystem.
	Filesystems bool

	// Buckets turns LiveListing off for Buckets.
	Buckets bool

	// KeepClientBuckets, when Buckets is true, preserves the stored
	// LiveListing on Buckets that only the server's clients read
	// (storage.Placement.OnlyClientsRead), so Varve still checks it before a
	// client's own refresh.
	KeepClientBuckets bool
}

// LiveListingOff wraps a Record so that selected storage kinds appear with
// LiveListing turned off. Services reading through it then refuse live reads
// of those storages before reaching a live reader, and refreshes without an
// explicit source read the inventory in use.
//
// Filesystems and Buckets choose which storage kinds have LiveListing turned
// off. When Buckets is true and Placement is non-nil, a Bucket that only the
// server's clients read (Placement().OnlyClientsRead) keeps its stored
// LiveListing.
type LiveListingOff struct {
	Record
	Filesystems bool
	Buckets     bool
	Placement   func() storage.Placement
}

var (
	_ Record                    = LiveListingOff{}
	_ storage.Repository        = LiveListingOff{}
	_ storage.RefreshRepository = LiveListingOff{}
	_ explore.Store             = LiveListingOff{}
)

// ListBuckets returns all Buckets with LiveListing adjusted per policy.
func (r LiveListingOff) ListBuckets(ctx context.Context) ([]storage.BucketRecord, error) {
	buckets, err := r.Record.ListBuckets(ctx)
	if !r.Buckets || len(buckets) == 0 {
		return buckets, err
	}
	adjusted := slices.Clone(buckets)
	for i := range adjusted {
		adjusted[i] = r.adjustBucket(adjusted[i])
	}
	return adjusted, err
}

// GetBucketBySlug returns the Bucket matching slug with LiveListing adjusted
// per policy.
func (r LiveListingOff) GetBucketBySlug(ctx context.Context, slug string) (storage.BucketRecord, error) {
	bucket, err := r.Record.GetBucketBySlug(ctx, slug)
	return r.adjustBucket(bucket), err
}

// GetBucketByID returns the Bucket matching id with LiveListing adjusted per
// policy.
func (r LiveListingOff) GetBucketByID(ctx context.Context, id extid.Payload) (storage.BucketRecord, error) {
	bucket, err := r.Record.GetBucketByID(ctx, id)
	return r.adjustBucket(bucket), err
}

// ListFilesystems returns all Filesystems with LiveListing adjusted per
// policy.
func (r LiveListingOff) ListFilesystems(ctx context.Context) ([]storage.FilesystemRecord, error) {
	filesystems, err := r.Record.ListFilesystems(ctx)
	if !r.Filesystems || len(filesystems) == 0 {
		return filesystems, err
	}
	adjusted := slices.Clone(filesystems)
	for i := range adjusted {
		adjusted[i] = r.adjustFilesystem(adjusted[i])
	}
	return adjusted, err
}

// GetFilesystemBySlug returns the Filesystem matching slug with LiveListing
// adjusted per policy.
func (r LiveListingOff) GetFilesystemBySlug(ctx context.Context, slug string) (storage.FilesystemRecord, error) {
	filesystem, err := r.Record.GetFilesystemBySlug(ctx, slug)
	return r.adjustFilesystem(filesystem), err
}

// GetFilesystemByID returns the Filesystem matching id with LiveListing
// adjusted per policy.
func (r LiveListingOff) GetFilesystemByID(ctx context.Context, id extid.Payload) (storage.FilesystemRecord, error) {
	filesystem, err := r.Record.GetFilesystemByID(ctx, id)
	return r.adjustFilesystem(filesystem), err
}

// GetFilesystemByLocator returns the Filesystem matching locator with
// LiveListing adjusted per policy.
func (r LiveListingOff) GetFilesystemByLocator(ctx context.Context, locator string) (storage.FilesystemRecord, error) {
	filesystem, err := r.Record.GetFilesystemByLocator(ctx, locator)
	return r.adjustFilesystem(filesystem), err
}

func (r LiveListingOff) adjustBucket(bucket storage.BucketRecord) storage.BucketRecord {
	if !r.Buckets {
		return bucket
	}
	if r.Placement != nil {
		bucket.LiveListing = bucket.LiveListing && r.Placement().OnlyClientsRead(bucket)
		return bucket
	}
	bucket.LiveListing = false
	return bucket
}

func (r LiveListingOff) adjustFilesystem(filesystem storage.FilesystemRecord) storage.FilesystemRecord {
	if !r.Filesystems {
		return filesystem
	}
	filesystem.LiveListing = false
	return filesystem
}
