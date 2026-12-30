// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"sync"

	"github.com/varveio/varve/internal/extid"
)

// InventoryDeletions remembers, while the process runs, which inventories each
// settlement and commit it made deleted (Inventory.deleted_inventory_ids). The
// record keeps no trace of them. A process has one, of its lister
// (InventoryLister.Deletions).
type InventoryDeletions struct {
	mu       sync.Mutex
	settling map[extid.Payload]*settlingInventory
	// deleted has an empty value for an inventory that deleted none, and no key
	// for one that this process did not settle or commit.
	deleted map[extid.Payload][]extid.Payload
}

func newInventoryDeletions() *InventoryDeletions {
	return &InventoryDeletions{settling: map[extid.Payload]*settlingInventory{}, deleted: map[extid.Payload][]extid.Payload{}}
}

// settlingInventory is the settlements of one inventory under way. ended closes
// when the last of them has.
type settlingInventory struct {
	calls int
	ended chan struct{}
}

// settle runs write, which settles the inventory id, and remembers what it
// deleted, unless that is nil: it settled nothing. A reader that finds the inventory settled before write returns waits
// for it in of.
func (deletions *InventoryDeletions) settle(id extid.Payload, write func() []extid.Payload) {
	deletions.mu.Lock()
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
		if deleted != nil {
			deletions.remember(id, deleted)
		}
		if under.calls--; under.calls == 0 {
			delete(deletions.settling, id)
			close(under.ended)
		}
	}()
	deleted = write()
}

// committed remembers what the commit of the inventory id deleted.
func (deletions *InventoryDeletions) committed(id extid.Payload, deleted []extid.Payload) {
	deletions.mu.Lock()
	defer deletions.mu.Unlock()
	deletions.remember(id, deleted)
}

// remember keeps deleted for id and forgets what those inventories deleted,
// which nobody can read again. The caller holds mu.
func (deletions *InventoryDeletions) remember(id extid.Payload, deleted []extid.Payload) {
	deletions.deleted[id] = deleted
	for _, gone := range deleted {
		delete(deletions.deleted, gone)
	}
}

// of are the inventories this process deleted when it settled or committed the
// inventory id: empty for none, and nil when it did neither and once ctx ends.
func (deletions *InventoryDeletions) of(ctx context.Context, id extid.Payload) []extid.Payload {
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
