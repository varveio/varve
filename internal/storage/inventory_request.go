// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"sync"
)

type inventoryRequestKey struct{}

// checkedInventory is what a check proved: the version at its location and
// pins, read with the server's credentials or without any.
type checkedInventory struct {
	location, manifestSHA256, snapshot string
	unsigned                           bool
}

func checkedVersion(ctx context.Context, handle InventoryHandleRecord) checkedInventory {
	return checkedInventory{
		location: handle.Location, manifestSHA256: handle.ManifestSHA256, snapshot: string(handle.Snapshot),
		unsigned: UnsignedInventoryRead(ctx),
	}
}

// WithInventoryRequest returns ctx for the reads of one client request, which
// check that each inventory version they read is still there once between them
// (CheckInventoryOnce). It must not outlive the request.
func WithInventoryRequest(ctx context.Context) context.Context {
	return context.WithValue(ctx, inventoryRequestKey{}, &sync.Map{})
}

// CheckInventoryOnce runs check, which proves that the version handle names
// is still at its location, unless one has passed in ctx's request
// (WithInventoryRequest). A check that fails is not kept.
func CheckInventoryOnce(ctx context.Context, handle InventoryHandleRecord, check func() error) error {
	if checked, _ := ctx.Value(inventoryRequestKey{}).(*sync.Map); checked != nil {
		if _, passed := checked.Load(checkedVersion(ctx, handle)); passed {
			return nil
		}
	}
	if err := check(); err != nil {
		return err
	}
	InventoryChecked(ctx, handle)
	return nil
}

// InventoryChecked marks the version handle names as checked in ctx's
// request, as opening it does.
func InventoryChecked(ctx context.Context, handle InventoryHandleRecord) {
	if checked, _ := ctx.Value(inventoryRequestKey{}).(*sync.Map); checked != nil {
		checked.Store(checkedVersion(ctx, handle), struct{}{})
	}
}
