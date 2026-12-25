// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"bytes"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestReadsGivenOneSecretTakeEachOthersCursors pages a Bucket's inventory
// with reads built with a cursor secret, and continues with other reads
// built with the same secret (Options.CursorSecret): the page follows.
// Reads built without it refuse the cursor.
func TestReadsGivenOneSecretTakeEachOthersCursors(t *testing.T) {
	ctx := t.Context()
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathtest.Dataset(t, swathtest.S3Objects))
	bucket, err := harness.record.store.GetBucketByID(ctx, id.Payload)
	if err != nil {
		t.Fatal(err)
	}
	secret := bytes.Repeat([]byte{7}, storage.MinCursorSecret)
	page := func(options listingread.Options, cursor *string) (explore.BucketChildrenResult, error) {
		reads := listingread.New(harness.record.store, options)
		defer func() { _ = reads.Close() }()
		return reads.ListBucketChildren(ctx, bucket, explore.BucketChildrenRequest{ID: id, Limit: 1, Cursor: cursor})
	}

	first, err := page(listingread.Options{CursorSecret: secret}, nil)
	if err != nil || first.NextCursor == nil {
		t.Fatalf("first page = (%+v, %v)", first, err)
	}
	second, err := page(listingread.Options{CursorSecret: secret}, first.NextCursor)
	if err != nil || len(second.Items) != 1 || second.Items[0].Path != "a/" {
		t.Fatalf("second page from other reads with the secret = (%+v, %v)", second, err)
	}
	_, err = page(listingread.Options{}, first.NextCursor)
	swathtest.AssertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)
}
