// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package testrecord is the conformance suite of a store of the record:
// the rules every store that keeps Varve's record must keep, stated once,
// through the interfaces the domain and the server read the record by, so
// that each store runs the same tests. A store's own tests call Run with a
// constructor of a new, empty store, as the SQLite store's do, and with
// what the store lacks (Lack), if anything. What a store does with its own
// engine, its schema, migrations, files and query plans, is tested beside
// it, not here. Only tests import it.
//
// A rule a test states either comes from the documentation of the
// interfaces and the contract, or is marked in the test's comment as
// "current behavior, not stated in the contract": what the SQLite store
// does today that a caller may rely on and no interface states.
package testrecord

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

// Store is what a store of the record implements that the suite's rules
// read it by, each interface whole: the domain's stores of resources,
// paths, observations, queries, inventories and stored figures, and the
// server's reads. The suite does not yet call every method of them: one
// no rule calls, such as those that resume or settle an inventory's
// listing, is untested here. The other store a store of the record
// implements (storage.OwnFolderRepository) joins it with the rules that
// call it.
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
	storage.InventoryReceiveStore
	storage.InventoryDeletionStore
	storage.StorageRemovalRepository
	storage.FiguresRepository
	server.Store
	seedStore
}

// seedStore writes in one call what the rules need a record to hold already.
// The product records inventories by InsertCommit and SettleCommit alone.
type seedStore interface {
	// InsertExternalInventory records a completed external inventory. When the
	// storage has one of its location and manifest, it writes nothing and returns
	// that one with false.
	InsertExternalInventory(ctx context.Context, row storage.ExternalInventory) (storage.InventoryRecord, bool, error)

	// PutInventoryInUse puts a completed inventory in use as the settlement of
	// its listing would.
	PutInventoryInUse(ctx context.Context, use storage.InventoryUse, now time.Time) (storage.InventoryUseResult, error)
}

// Open returns a new store that holds nothing, for t alone, with an absolute
// listing home so handles of managed and received inventories in use can be
// read. It fails t when it cannot, and closes the store when t ends.
type Open func(t *testing.T) Store

// Run runs every rule of the suite against stores that open returns, each
// rule as a subtest of t on a store of its own.
//
// A store that keeps part of the contract names what it lacks. A rule, or
// the part of one, that needs it is then a skipped subtest whose message
// names the lack, and every other rule runs. Where the contract states
// what a store that lacks it answers, the rule asserts that answer
// instead. A store that lacks something it does not name fails the rules
// that need it.
//
// The rules of the suite's core run whatever the store declares. Run fails
// when a lack would skip one, or a part of one that no lack may leave out,
// and when one did not run, unless go test's own flags (-run, -skip) left it
// out or it does not apply to this platform.
//
// A store that declares anything passes for less than the contract, so its
// test must compare the whole of Result.Skipped, not its length, with a
// literal list checked in beside it, and must run in CI without a -run or
// -skip that selects among the rules: a filtered run may skip fewer rules and
// is not held to the whole core. A change of that list is then reviewed as
// the change of what the store is tested for that it is. Run also logs the
// counts and the names in one line, which go test prints with -v.
func Run(t *testing.T, open Open, lacks ...Lack) Result {
	t.Helper()
	return runRules(t, rules, open, lacks)
}

// Result is what a run of the suite ran and what it skipped for the lacks
// the store declares.
type Result struct {
	// Skipped are the names of the rules, and parts of rules, skipped for
	// a lack, sorted and relative to the test that called Run.
	Skipped []string
	// Ran is how many rules ran, whole or but for a part in Skipped, and
	// SkippedRules how many were skipped whole. A rule go test's flags left
	// out, or that does not apply to this platform, is in neither.
	Ran, SkippedRules int
}

// rules are the suite's rules, in groups.
var rules = []group{
	{"Machines", machineRules},
	{"Filesystems", filesystemRules},
	{"Buckets", bucketRules},
	{"CloudAccounts", cloudAccountRules},
	{"Resources", resourceRules},
	{"Removals", removalRules},
	{"Paths", pathRules},
	{"Metadata", metadataRules},
	{"Observations", observationRules},
	{"Queries", queryRules},
	{"Inventories", inventoryRules},
	{"ExternalInventories", externalInventoryRules},
	{"InventoryUse", inventoryUseRules},
	{"ListingSettlements", listingSettlementRules},
	{"InventoryVersions", inventoryVersionRules},
	{"VersionFigures", versionFiguresRules},
	{"Figures", figuresRules},
	{"FiguresFold", figuresFoldRules},
	{"Status", statusRules},
}

// runRules is Run of groups.
func runRules(t *testing.T, groups []group, open Open, lacks []Lack) Result {
	t.Helper()
	for _, lack := range lacks {
		if _, known := lackNames[lack]; !known {
			t.Fatalf("%s is not a lack the suite knows", lack)
		}
	}
	s := &suite{open: open, lacks: lacks, name: t.Name(), core: coreOf(groups)}
	s.checkCore(t, groups)
	s.run(t, groups)

	slices.Sort(s.skipped)
	result := Result{Skipped: s.skipped, Ran: countRules(s.ran), SkippedRules: countRules(s.skipped)}
	if len(lacks) > 0 {
		t.Logf("the store declares %v; %d rules ran and %d were skipped; %d rules or parts of rules skipped: %s",
			lacks, result.Ran, result.SkippedRules, len(s.skipped), strings.Join(s.skipped, ", "))
	}
	s.wantCore(t)
	return result
}

// suite is one run of the suite, which every rule is given.
type suite struct {
	open  Open
	lacks []Lack
	// core are the names of the rules no lack skips (coreOf).
	core []string
	// name is the name of the test that runs the suite, and skipped are
	// the names under it of the subtests skipped for a lack.
	name    string
	skipped []string
	// ran are the names of the rules, and groups of them, that ran, and
	// excused of those that go test's flags left out or that do not apply
	// to this platform.
	ran, excused []string
}

// nameOf is t's name under the test that runs the suite.
func (s *suite) nameOf(t *testing.T) string {
	return strings.TrimPrefix(t.Name(), s.name+"/")
}

// countRules is how many of names are a whole rule's, not a group's or a
// part of a rule's.
func countRules(names []string) int {
	count := 0
	for _, name := range names {
		if strings.Count(name, "/") == 1 {
			count++
		}
	}
	return count
}

// group is rules of one subject, run as the subtests of one named name.
type group struct {
	name  string
	rules []rule
}

// rule is one rule of the suite: its subtest's name, its test, and whether
// it is of the core, which no lack skips whole.
type rule struct {
	name string
	test func(*testing.T, *suite)
	core bool
}

// core and skippable say, as rule.core, whether a rule is of the core.
const (
	core      = true
	skippable = false
)

// run runs the rules of each of groups, a group as a subtest of t and its
// rules as subtests of that, in order.
func (s *suite) run(t *testing.T, groups []group) {
	t.Helper()
	for _, group := range groups {
		s.subtest(t, group.name, func(t *testing.T) {
			for _, rule := range group.rules {
				s.subtest(t, rule.name, func(t *testing.T) { rule.test(t, s) })
			}
		})
	}
}

// subtest runs test as the subtest name of t, a group or a rule. One that
// t.Run does not start is one go test's flags leave out.
func (s *suite) subtest(t *testing.T, name string, test func(*testing.T)) {
	t.Helper()
	started := false
	t.Run(name, func(t *testing.T) {
		started = true
		defer func() {
			if !t.Skipped() {
				s.ran = append(s.ran, s.nameOf(t))
			}
		}()
		test(t)
	})
	if !started {
		s.excused = append(s.excused, strings.TrimPrefix(t.Name()+"/"+name, s.name+"/"))
	}
}

// notHere skips the rule t, which does not apply to this platform because
// of reason.
func (s *suite) notHere(t *testing.T, reason string) {
	t.Helper()
	s.excused = append(s.excused, s.nameOf(t))
	t.Skip(reason)
}
