// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"sync"

	"github.com/varveio/varve/internal/extid"
)

// settledDeletions remembers, while the process runs, which inventories the
// retention of each settlement it made deleted (Inventory.deleted_inventories).
// The record keeps no trace of them.
type settledDeletions struct {
	mu       sync.Mutex
	settling map[extid.Payload]*settlingInventory
	deleted  map[extid.Payload][]extid.Payload
}

// settlingInventory is the settlements of one inventory under way. ended closes
// when the last of them has.
type settlingInventory struct {
	calls int
	ended chan struct{}
}

// settle runs write, which settles the inventory id, and remembers what it
// deleted. A reader that finds the inventory settled before write returns waits
// for it in of.
func (deletions *settledDeletions) settle(id extid.Payload, write func() []extid.Payload) {
	deletions.mu.Lock()
	if deletions.settling == nil {
		deletions.settling = map[extid.Payload]*settlingInventory{}
		deletions.deleted = map[extid.Payload][]extid.Payload{}
	}
	under := deletions.settling[id]
	if under == nil {
		under = &settlingInventory{ended: make(chan struct{})}
		deletions.settling[id] = under
	}
	under.calls++
	deletions.mu.Unlock()

	var deleted []extid.Payload
	defer func() {
		deletions.mu.Lock()
		defer deletions.mu.Unlock()
		if len(deleted) > 0 {
			deletions.deleted[id] = deleted
		}
		if under.calls--; under.calls == 0 {
			delete(deletions.settling, id)
			close(under.ended)
		}
	}()
	deleted = write()
}

// of are the inventories this process deleted when it settled the inventory id,
// nil for none and once ctx ends.
func (deletions *settledDeletions) of(ctx context.Context, id extid.Payload) []extid.Payload {
	for {
		deletions.mu.Lock()
		under, deleted := deletions.settling[id], deletions.deleted[id]
		deletions.mu.Unlock()
		if under == nil {
			return deleted
		}
		select {
		case <-under.ended:
		case <-ctx.Done():
			return nil
		}
	}
}
