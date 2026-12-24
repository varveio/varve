// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// TestIndexLimitRefusesUse refuses a listing whose key indexes need more
// memory than a read keeps with the reason index_too_large, wherever it is
// read, and any other failure as unreadable.
func TestIndexLimitRefusesUse(t *testing.T) {
	ctx := context.Background()
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	inventory := extid.Payload{2}
	marked := fmt.Errorf("reading: %w", ErrIndexLimit)
	other := errors.New("reading failed")

	for name, test := range map[string]struct {
		err  error
		want string
	}{
		"use of a marked failure":            {unreadable(ctx, id, inventory, marked), UseRefusedIndexLimit},
		"use of another failure":             {unreadable(ctx, id, inventory, other), UseRefusedUnreadable},
		"named read of a marked failure":     {namedUnreadable(ctx, id, inventory, marked), UseRefusedIndexLimit},
		"read in use of a marked failure":    {InventoryUnreadable(id, inventory, marked), UseRefusedIndexLimit},
		"read in use of another failure":     {InventoryUnreadable(id, inventory, other), UseRefusedUnreadable},
		"use after a read in use refused it": {unreadable(ctx, id, inventory, InventoryUnreadable(id, inventory, marked)), UseRefusedIndexLimit},
	} {
		refused := refusal(t, test.err)
		if refused.Code() != apierr.CodeInventoryNotUsable || refused.Details()["reason"] != test.want {
			t.Errorf("%s: %s %v, want INVENTORY_NOT_USABLE with reason %s", name, refused.Code(), refused.Details(), test.want)
		}
	}
}

// TestAnInternalFailureIsNoRefusalOfTheListing keeps an internal failure of
// the server as it is, wherever the listing is read: it says nothing of the
// listing, so nothing records it as the inventory's use_error.
func TestAnInternalFailureIsNoRefusalOfTheListing(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	inventory := extid.Payload{2}
	internal := fmt.Errorf("reading: %w", apierr.New(apierr.CodeInternal, "the read was not admitted", nil))
	for name, err := range map[string]error{
		"use":         unreadable(t.Context(), id, inventory, internal),
		"read in use": InventoryUnreadable(id, inventory, internal),
		"named":       namedUnreadable(t.Context(), id, inventory, internal),
	} {
		if _, refused := UseRefusal(err); err != internal || refused {
			t.Errorf("%s = %v, refused %t; want the failure itself", name, err, refused)
		}
	}
}
