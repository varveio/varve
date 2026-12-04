// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// addTestBucket adds bucket through the v1 add, as createStorage does, and
// returns its ID.
func addTestBucket(t *testing.T, service *storage.Service, bucket storage.NewBucket) extid.StorageID {
	t.Helper()
	resource, _, err := service.AddBucket(t.Context(), bucket)
	if err != nil {
		t.Fatal(err)
	}

	return resource.ID()
}
