// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "testing"

func TestPublishedRefreshFrom(t *testing.T) {
	inventory, live, machine := RefreshFromInventory, RefreshFromLive, "lab"
	for _, test := range []struct {
		name  string
		owner InventoryHandleOwner
		want  *RefreshFrom
	}{
		{"a Bucket's first handle takes the default", InventoryHandleOwner{}, nil},
		{"a Bucket keeps its handle's own", InventoryHandleOwner{Attached: true}, nil},
		{"a Filesystem's first handle is live", InventoryHandleOwner{Filesystem: true}, &live},
		{"a Filesystem keeps its handle's own", InventoryHandleOwner{Filesystem: true, Attached: true}, nil},
		{"another machine's first handle is the inventory", InventoryHandleOwner{Filesystem: true, Machine: &machine}, &inventory},
		{"another machine's is always the inventory", InventoryHandleOwner{Filesystem: true, Machine: &machine, Attached: true}, &inventory},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := PublishedRefreshFrom(test.owner)
			if (got == nil) != (test.want == nil) || got != nil && *got != *test.want {
				t.Fatalf("preference = %v, want %v", got, test.want)
			}
		})
	}
}
