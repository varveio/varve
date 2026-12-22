// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package testrecord is the conformance suite of a store of the record:
// the rules every store that keeps Varve's record must keep, stated once,
// through the interfaces the domain and the server read the record by, so
// that each store runs the same tests. A store's own tests call Run with a
// constructor of a new, empty store, as the SQLite store's do. What a
// store does with its own engine, its schema, migrations, files and query
// plans, is tested beside it, not here. Only tests import it.
//
// A rule a test states either comes from the documentation of the
// interfaces and the contract, or is marked in the test's comment as
// "current behavior, not stated in the contract": what the SQLite store
// does today that a caller may rely on and no interface states.
package testrecord

import (
	"testing"

	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

// Store is what a store of the record implements that the suite's rules
// read it by, each interface whole: the domain's stores of resources,
// paths, observations, queries, inventories and stored figures, and the
// server's reads. The suite does not yet call every method of them: one
// no rule calls, such as those that resume or settle an inventory's
// listing, is untested here. The other stores a store of the record
// implements (storage.OwnFolderRepository,
// storage.StorageRemovalRepository) join it with the rules that call them.
type Store interface {
	storage.FilesystemRepository
	storage.BucketRepository
	storage.CloudAccountRepository
	storage.MachineRepository
	storage.InventoryRepository
	storage.PathRepository
	storage.RefreshRepository
	storage.QueryRepository
	storage.InventoryListStore
	storage.InventoryImportStore
	storage.InventoryDeletionStore
	storage.FiguresRepository
	server.Store
}

// Open returns a new store that holds nothing, for t alone. It fails t when
// it cannot, and closes the store when t ends.
type Open func(t *testing.T) Store

// Run runs every rule of the suite against stores that open returns, each
// rule as a subtest of t on a store of its own.
func Run(t *testing.T, open Open) {
	runRules(t, open, []rule{
		{"Machines", testMachines},
		{"Filesystems", testFilesystems},
		{"Buckets", testBuckets},
		{"CloudAccounts", testCloudAccounts},
		{"Resources", testResources},
		{"Paths", testPaths},
		{"Metadata", testMetadata},
		{"Observations", testObservations},
		{"Queries", testQueries},
		{"Inventories", testInventories},
		{"Figures", testFigures},
		{"Status", testStatus},
	})
}

// rule is one rule of the suite: its subtest's name and its test.
type rule struct {
	name string
	test func(*testing.T, Open)
}

// runRules runs each of rules as a subtest of t, in order, on stores that
// open returns.
func runRules(t *testing.T, open Open, rules []rule) {
	t.Helper()
	for _, each := range rules {
		t.Run(each.name, func(t *testing.T) { each.test(t, open) })
	}
}
