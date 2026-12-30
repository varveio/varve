// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"sync"
)

type inventoryRequestKey struct{}

// inventoryRequest is the inventory versions whose manifest one client
// request has found to be the recorded one, until the request ends.
type inventoryRequest struct {
	mu      sync.Mutex
	ended   bool
	checked map[checkedInventory]struct{}
}

// checkedInventory is what a check of a manifest proved: the version at its
// location and pins, read with the server's credentials or without any.
type checkedInventory struct {
	location, manifestSHA256, snapshot string
	unsigned                           bool
}

// WithInventoryRequest returns ctx for the reads of one client request, which
// check the manifest of each inventory version they read once between them
// (CheckInventoryOnce), and the function that ends the request. A read that
// outlives the request, or whose context has none, makes a check of its own.
func WithInventoryRequest(ctx context.Context) (context.Context, func()) {
	request := &inventoryRequest{checked: map[checkedInventory]struct{}{}}
	return context.WithValue(ctx, inventoryRequestKey{}, request), func() {
		request.mu.Lock()
		request.ended = true
		request.mu.Unlock()
	}
}

// CheckInventoryOnce runs check, which proves that the manifest of the
// version handle names is still the one it records, unless a check of that
// version has passed in ctx's request (WithInventoryRequest). A check that
// fails is not kept: the next read checks again. Reads of one request that
// check at once can each run theirs.
func CheckInventoryOnce(ctx context.Context, handle InventoryHandleRecord, check func() error) error {
	request, _ := ctx.Value(inventoryRequestKey{}).(*inventoryRequest)
	if request == nil {
		return check()
	}
	version := checkedInventory{
		location: handle.Location, manifestSHA256: handle.ManifestSHA256, snapshot: string(handle.Snapshot),
		unsigned: UnsignedInventoryRead(ctx),
	}
	request.mu.Lock()
	_, passed := request.checked[version]
	passed = passed && !request.ended
	request.mu.Unlock()
	if passed {
		return nil
	}

	if err := check(); err != nil {
		return err
	}
	request.mu.Lock()
	request.checked[version] = struct{}{}
	request.mu.Unlock()
	return nil
}
