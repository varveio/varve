// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// ErrNotListable marks a live read that the storage's lister refused as one
// it cannot vouch for: a walk of an Azure container whose storage account
// has a hierarchical namespace, or does not say which it has, or a level of
// one that cannot be enumerated in the order of its keys' bytes. Such a
// read is STORAGE_NOT_LISTABLE, and nothing of it is published or answered.
var ErrNotListable = errors.New("storage: the lister cannot vouch for this live read")

// IsDirectoryBucket reports whether name identifies an S3 directory bucket
// (S3 Express One Zone). Varve does not list these buckets because S3 does
// not list their keys in byte order.
func IsDirectoryBucket(provider BucketProvider, name string) bool {
	return provider == BucketProviderS3 && strings.HasSuffix(name, "--x-s3")
}

// LevelNotListable is STORAGE_NOT_LISTABLE for a live listing of one level
// of bucket that its lister refused (ErrNotListable).
func LevelNotListable(id extid.StorageID, bucket BucketRecord) error {
	message := "Varve cannot list this level of " + bucket.Slug + ": Azure does not give it in the order of its keys' bytes, " +
		"or it holds a blob marked as a directory and the storage account's namespace could not be determined"
	return notListable(id, bucket, message)
}

// ReadNotListable is STORAGE_NOT_LISTABLE for a live refresh of a path of
// bucket that its lister refused (ErrNotListable).
func ReadNotListable(id extid.StorageID, bucket BucketRecord) error {
	return readNotListable(id, bucket)
}

// readNotListable is ReadNotListable.
func readNotListable(id extid.StorageID, bucket BucketRecord) error {
	message := "Varve cannot list " + bucket.Slug + ": its storage account has a hierarchical namespace, or does not say which it has"
	return notListable(id, bucket, message)
}

func notListable(id extid.StorageID, bucket BucketRecord, message string) error {
	return apierr.New(codeStorageNotListable, message, map[string]any{
		"storage_id": id.String(),
		"protocol":   ProviderName(bucket.Provider),
	})
}
