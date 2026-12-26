// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

func TestInventoryChildrenHandleReadFailureIsUnavailable(t *testing.T) {
	source := newListingSource(failingHandleReader{})
	_, err := source.ListBucketChildren(context.Background(), testBucketRecord(), explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 10})
	swathtest.AssertBucketChildrenCode(t, err, apierr.CodeUnavailable)
}

type failingHandleReader struct{}

func (failingHandleReader) GetInventoryRecord(context.Context, extid.Payload) (storage.InventoryRecord, error) {
	return storage.InventoryRecord{}, errors.New("invalid stored timestamp")
}

func (failingHandleReader) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return storage.InventoryHandleRecord{}, false, errors.New("invalid stored timestamp")
}
