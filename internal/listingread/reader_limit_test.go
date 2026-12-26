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
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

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
