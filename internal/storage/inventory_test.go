// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "testing"

func TestPublishedRefreshFrom(t *testing.T) {
	inventory, live, machine := RefreshFromInventory, RefreshFromLive, "lab"
	for _, test := range []struct {
		name      string
		owner     InventoryHandleOwner
		requested *RefreshFrom
		want      *RefreshFrom
	}{
		{"a Bucket keeps its handle's own", InventoryHandleOwner{Attached: true}, nil, nil},
		{"a Bucket takes the requested one", InventoryHandleOwner{}, &live, &live},
		{"a Filesystem's first handle is live", InventoryHandleOwner{Filesystem: true}, nil, &live},
		{"a Filesystem keeps its handle's own", InventoryHandleOwner{Filesystem: true, Attached: true}, nil, nil},
		{"a Filesystem takes the requested one", InventoryHandleOwner{Filesystem: true}, &inventory, &inventory},
		{"another machine's is the inventory", InventoryHandleOwner{Filesystem: true, Machine: &machine, Attached: true}, nil, &inventory},
		{"another machine's is never live", InventoryHandleOwner{Filesystem: true, Machine: &machine}, &live, &inventory},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := PublishedRefreshFrom(test.owner, test.requested)
			if (got == nil) != (test.want == nil) || got != nil && *got != *test.want {
				t.Fatalf("preference = %v, want %v", got, test.want)
			}
		})
	}
}
