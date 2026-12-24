// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// BucketRepository stores Buckets: their lookup and creation; and, of a
// Filesystem or a Bucket, an update, with optional changes to the
// inventory in use or an Azure account's pricing.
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
	// UpdateStorage finds the storage ref names and applies change to it in
	// one write transaction, writing what differs with the time now and
	// nothing when nothing does, and answers the storage read back in the
	// same transaction. A slug another resource has is a
	// *SlugConflictError. It applies options in the same transaction, as
	// UpdateStorageOptions states; a zero options value writes only change.
	// A result of change that CheckStorageIdentity refuses is refused, and
	// nothing is written.
	UpdateStorage(ctx context.Context, ref StorageRef, now time.Time, change StorageChange, options UpdateStorageOptions) (Resource, error)
}
