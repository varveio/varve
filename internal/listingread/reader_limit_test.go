// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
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
	reads := New(harness.record.store, Options{Datasets: DatasetReads{Limits: seekparquet.Limits{PageBytes: 1}}})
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

// failingScanner is the objects of a listing whose scan fails with err.
type failingScanner struct {
	err error
}

func (scanner failingScanner) ScanBatches(context.Context, []byte, int, func(usage.Batch) error) error {
	return scanner.err
}

// TestAMountScanPastAReaderLimitNamesTheInventory scans the objects of one
// Filesystem's listing for a machine usage report, as MachineUsage counts
// each mount, and meets a limit of the reader: it is refused as that
// inventory, named by its identity (INVENTORY_NOT_USABLE), with the
// reason unreadable for a page past its limit and index_too_large for the
// key indexes, as a report of the Filesystem alone refuses it.
func TestAMountScanPastAReaderLimitNamesTheInventory(t *testing.T) {
	ctx := t.Context()
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	inventory := extid.Payload{9}
	handle := storage.InventoryHandleRecord{InventoryID: &inventory}
	for limit, reason := range map[seekparquet.LimitName]string{
		seekparquet.LimitPageBytes:   storage.UseRefusedUnreadable,
		seekparquet.LimitIndexMemory: storage.UseRefusedIndexLimit,
	} {
		failed := fmt.Errorf("read a page: %w", &seekparquet.LimitError{Limit: limit, Value: 2, Max: 1})
		scan := indexLimitedScan{Scanner: failingScanner{err: failed}, id: id, handle: handle}
		err := usageFailure(ctx, scan.ScanBatches(ctx, nil, 1, func(usage.Batch) error { return nil }))
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || refusal.Details()["reason"] != reason ||
			refusal.Details()["inventory_id"] != extid.NewInventoryID(inventory).String() {
			t.Errorf("a scan past %s = %v, want INVENTORY_NOT_USABLE, %s, naming the inventory", limit, err, reason)
		}
	}
}
