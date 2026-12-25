// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"errors"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestAListingPastAReaderLimitIsRefused browses, and reads a usage report
// of, a Bucket's inventory with reads whose page limit no page of it meets
// (Options.Datasets): each is refused as a listing that reading again
// meets again, never as a server that is unavailable for now. An
// inventory of the record is one that cannot be read
// (INVENTORY_NOT_USABLE, unreadable); a handle that names
// no inventory is refused (INVALID_REQUEST).
func TestAListingPastAReaderLimitIsRefused(t *testing.T) {
	ctx := t.Context()
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathtest.Dataset(t, swathtest.S3Objects))
	bucket, err := harness.record.store.GetBucketByID(ctx, id.Payload)
	if err != nil {
		t.Fatal(err)
	}
	attached, found, err := harness.record.store.GetInventoryHandle(ctx, id)
	if err != nil || !found {
		t.Fatalf("inventory handle: found %t, error %v", found, err)
	}
	recorded := attached
	attached.InventoryID = nil
	reads := listingread.New(harness.record.store, listingread.Options{Datasets: listingread.DatasetReads{Limits: seekparquet.Limits{PageBytes: 1}}})
	t.Cleanup(func() { _ = reads.Close() })

	for _, read := range []struct {
		name   string
		handle storage.InventoryHandleRecord
		code   apierr.Code
	}{
		{"of the record", recorded, apierr.CodeInventoryNotUsable},
		{"attached", attached, apierr.CodeInvalidRequest},
	} {
		_, browseErr := reads.ListBucketChildren(ctx, bucket, explore.BucketChildrenRequest{ID: id, Handle: &read.handle, Limit: 10})
		_, _, usageErr := reads.BucketUsage(ctx, bucket, explore.StorageUsageRequest{ID: id, Handle: &read.handle})
		for name, err := range map[string]error{"browsing": browseErr, "a usage report": usageErr} {
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != read.code || read.code == apierr.CodeInventoryNotUsable && refusal.Details()["reason"] != storage.UseRefusedUnreadable {
				t.Errorf("%s of an inventory %s = %v, want %s", name, read.name, err, read.code)
			}
		}
	}
}
