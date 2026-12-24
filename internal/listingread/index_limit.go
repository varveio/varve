// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// indexLimit reports whether err is the reader's refusal to keep more key
// page indexes than Limits.IndexMemory allows: a listing too large for the
// memory a read keeps, not a fault of the listing.
func indexLimit(err error) bool {
	var limit *seekparquet.LimitError
	return errors.As(err, &limit) && limit.Limit == seekparquet.LimitIndexMemory
}

// readerLimit reports whether err is the reader's refusal to read past one
// of its limits other than the index limit (indexLimit): a listing larger,
// in some part, than a read of this server takes, which reading it again
// meets again.
func readerLimit(err error) bool {
	var limit *seekparquet.LimitError
	return errors.As(err, &limit) && limit.Limit != seekparquet.LimitIndexMemory
}

// markIndexLimit is err, a failure to open or read a recorded listing,
// marked with storage.ErrIndexLimit when it is the index limit
// (indexLimit), so that storage refuses the inventory with the reason
// index_too_large; any other error is returned as it is.
func markIndexLimit(err error) error {
	if !indexLimit(err) {
		return err
	}
	return fmt.Errorf("%w: %w", storage.ErrIndexLimit, err)
}

// indexLimitRefusal is INVENTORY_NOT_USABLE with the reason index_too_large
// for the inventory handle records, when err, met reading it, is the
// index limit (indexLimit); any other error, and any error of a handle
// that records no inventory, is returned as it is.
func indexLimitRefusal(id extid.StorageID, handle storage.InventoryHandleRecord, err error) error {
	if handle.InventoryID == nil || !indexLimit(err) {
		return err
	}
	return apierr.Wrap(apierr.CodeInventoryNotUsable, "the key indexes of the listing of the inventory in use need more memory than a read keeps", map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(*handle.InventoryID).String(),
		"reason":       storage.UseRefusedIndexLimit,
	}, storage.ErrIndexLimit)
}

// readerLimitRefusal is indexLimitRefusal of err, and INVENTORY_NOT_USABLE
// with the reason unreadable for the inventory handle records when err is
// past another of the reader's limits (readerLimit), which reading it
// again meets again; any other error, and any error of a handle that
// records no inventory, is returned as it is.
func readerLimitRefusal(id extid.StorageID, handle storage.InventoryHandleRecord, err error) error {
	if handle.InventoryID == nil || !readerLimit(err) {
		return indexLimitRefusal(id, handle, err)
	}
	return apierr.New(apierr.CodeInventoryNotUsable, "the listing of the inventory in use cannot be read", map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(*handle.InventoryID).String(),
		"reason":       storage.UseRefusedUnreadable,
	})
}

// indexLimitedScan is the objects of the inventory handle records, whose
// scans refuse a limit of the reader as readerLimitRefusal does, while the
// inventory a scan of several reads is still known.
type indexLimitedScan struct {
	usage.Scanner
	id     extid.StorageID
	handle storage.InventoryHandleRecord
}

// ScanBatches scans as the objects do.
func (scan indexLimitedScan) ScanBatches(ctx context.Context, prefix []byte, workers int, fn func(usage.Batch) error) error {
	return readerLimitRefusal(scan.id, scan.handle, scan.Scanner.ScanBatches(ctx, prefix, workers, fn))
}
