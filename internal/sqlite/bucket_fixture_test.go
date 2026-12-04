// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// addTestBucket adds record's Bucket through the v1 writer, admitting it and
// any repeat, and returns the Bucket the store holds.
func addTestBucket(t testing.TB, store *Store, record storage.BucketRecord) storage.BucketRecord {
	t.Helper()
	resource, _, err := store.AddBucket(t.Context(), storage.BucketAddition{
		Record: record,
		Repeat: func(storage.Resource) error { return nil },
		Admit:  func() error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	return *resource.Bucket
}
