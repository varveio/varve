// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// BucketRepository stores Buckets: their lookup, creation and change, and
// the live-listing setting of a Filesystem or a Bucket.
type BucketRepository interface {
	// AddBucket adds addition's Bucket with its root in one transaction and
	// reports true, or reports false and adds nothing when a Bucket of the
	// same identity is recorded; either way it answers the Bucket read back
	// in the same transaction. A slug another resource has is a
	// *SlugConflictError.
	AddBucket(context.Context, BucketAddition) (Resource, bool, error)
	ListBuckets(context.Context) ([]BucketRecord, error)
	GetBucketBySlug(context.Context, string) (BucketRecord, error)
	GetBucketByID(context.Context, extid.Payload) (BucketRecord, error)
	SetLiveListing(context.Context, extid.StorageID, bool, time.Time) error
	// UpdateStorage finds the storage ref names and applies change to it in
	// one write transaction, writing what differs with the time now and
	// nothing when nothing does, and answers the storage read back in the
	// same transaction. A slug another resource has is a
	// *SlugConflictError.
	UpdateStorage(ctx context.Context, ref StorageRef, now time.Time, change StorageChange) (Resource, error)
}
