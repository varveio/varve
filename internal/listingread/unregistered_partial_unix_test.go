// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingread_test

import (
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// partialFolder is a record whose Filesystem work holds data/sub, a
// folder that is not registered, with data/sub/locked, which the test
// keeps from being read after the inventory in use listed it in full.
// data, data/sub/open and data/sub/locked/inner are registered.
type partialFolder struct {
	*listerRecord
	inventory string
	locked    string
}

// newPartialFolderHome is newPartialFolderLocked with Varve's home at
// home, a folder of the listed tree, so that the listing leaves out its
// own output folder there; "" keeps the home outside the tree.
func newPartialFolderHome(t *testing.T, lockedFirst bool, home string) partialFolder {
	t.Helper()
	var record *listerRecord
	_, listed := swathtest.ListPartialFolder(t, lockedFirst, home, func(homeAt, work string) swathtest.Lister {
		record = openListerRecord(t, Home(homeAt), work)
		return record.Lister
	})
	return partialFolder{listerRecord: record, inventory: listed.Inventory, locked: listed.Locked}
}
