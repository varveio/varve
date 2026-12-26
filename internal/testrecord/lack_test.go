// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/testrecord"
)

// everyLack is every lack there is.
var everyLack = []testrecord.Lack{
	testrecord.NoOwnMachine,
	testrecord.NoMachinePathReads,
	testrecord.NoTagPagesWithoutOwn,
	testrecord.NoQueryByPath,
	testrecord.NoGroupsUnderCondition,
}

// errLacking is what partialStore answers for what it lacks.
var errLacking = apierr.New(apierr.CodeNotImplemented, "the store lacks this", nil)

// partialStore is the SQLite store without what everyLack names. It refuses
// each write that would create the record's own machine.
type partialStore struct {
	*sqlite.Store
	// machineRead is the one read of a machine's paths the store lacks, ""
	// for each of them.
	machineRead string
}

// lacksRead reports whether the store lacks the read of id's paths.
func (s partialStore) lacksRead(id extid.StorageOrMachineID, read string) bool {
	return id.Type == extid.Machine && (s.machineRead == "" || s.machineRead == read)
}

// AddFilesystem refuses a Filesystem of the record's own machine.
func (s partialStore) AddFilesystem(ctx context.Context, addition storage.FilesystemAddition) (storage.FilesystemAdded, error) {
	if addition.Machine == nil {
		return storage.FilesystemAdded{}, errLacking
	}
	return s.Store.AddFilesystem(ctx, addition)
}

func (partialStore) UpdateRecordMachine(context.Context, storage.OwnMachine, storage.MachineUpdate, time.Time) (storage.MachineRecord, error) {
	return storage.MachineRecord{}, errLacking
}

func (s partialStore) GetRegisteredPath(ctx context.Context, id extid.StorageOrMachineID, path string) (storage.PathRecord, error) {
	if s.lacksRead(id, "GetRegisteredPath") {
		return storage.PathRecord{}, errLacking
	}
	return s.Store.GetRegisteredPath(ctx, id, path)
}

func (s partialStore) GetMetadataState(ctx context.Context, id extid.StorageOrMachineID, path string) (storage.MetadataState, error) {
	if s.lacksRead(id, "GetMetadataState") {
		return storage.MetadataState{}, errLacking
	}
	return s.Store.GetMetadataState(ctx, id, path)
}

func (s partialStore) NearestRegisteredAncestor(ctx context.Context, id extid.StorageOrMachineID, path string) (string, error) {
	if s.lacksRead(id, "NearestRegisteredAncestor") {
		return "", errLacking
	}
	return s.Store.NearestRegisteredAncestor(ctx, id, path)
}

func (s partialStore) ListTagsForPaths(ctx context.Context, id extid.StorageOrMachineID, paths []string) ([]storage.TagRecord, error) {
	if s.lacksRead(id, "ListTagsForPaths") {
		return nil, errLacking
	}
	return s.Store.ListTagsForPaths(ctx, id, paths)
}

// lacksOwn is errLacking when the record has a path of Varve's own, which
// the store cannot leave out of its tag pages: when a row carries
// storage.OwnContentsTag.
func (s partialStore) lacksOwn(ctx context.Context) error {
	page, err := s.Store.ListTagValuePage(ctx, storage.OwnContentsTag, storage.TagListQuery{Limit: 1})
	if err == nil && page.Total > 0 {
		return errLacking
	}
	return err
}

func (s partialStore) ListTagKeyPage(ctx context.Context, query storage.TagListQuery) (storage.TagKeyPage, error) {
	if query.LeaveOutOwn {
		if err := s.lacksOwn(ctx); err != nil {
			return storage.TagKeyPage{}, err
		}
	}
	return s.Store.ListTagKeyPage(ctx, query)
}

func (s partialStore) ListTagValuePage(ctx context.Context, key string, query storage.TagListQuery) (storage.TagValuePage, error) {
	if query.LeaveOutOwn {
		if err := s.lacksOwn(ctx); err != nil {
			return storage.TagValuePage{}, err
		}
	}
	return s.Store.ListTagValuePage(ctx, key, query)
}

func (s partialStore) QueryPaths(ctx context.Context, query storage.PathQuery) (storage.PathQueryResult, error) {
	groups := len(query.GroupKeys) > 0 || query.Summary
	if query.Filter.Path != nil || groups && storage.UnselectedCondition(query.Filter.Condition) != nil {
		return storage.PathQueryResult{}, errLacking
	}
	return s.Store.QueryPaths(ctx, query)
}

// refusingStore is a partialStore that refuses to read the record's own
// machine, where the contract has it answer that there is none.
type refusingStore struct {
	partialStore
}

func (refusingStore) GetRecordMachine(context.Context) (*storage.MachineRecord, error) {
	return nil, errLacking
}

// brokenStore is a partialStore that writes less of a Filesystem than it is
// given.
type brokenStore struct {
	partialStore
	// add changes an addition before it is written, and update a storage an
	// update changes, given as it was before.
	add    func(*storage.FilesystemAddition)
	update func(before storage.FilesystemRecord, changed *storage.FilesystemRecord)
}

func (s brokenStore) AddFilesystem(ctx context.Context, addition storage.FilesystemAddition) (storage.FilesystemAdded, error) {
	if s.add != nil {
		s.add(&addition)
	}
	return s.partialStore.AddFilesystem(ctx, addition)
}

func (s brokenStore) UpdateStorage(ctx context.Context, ref storage.StorageRef, now time.Time, change storage.StorageChange, options storage.UpdateStorageOptions) (storage.Resource, error) {
	return s.partialStore.UpdateStorage(ctx, ref, now, func(current storage.Resource, record storage.RecordLookup) (storage.Resource, error) {
		var before storage.FilesystemRecord
		if current.Filesystem != nil {
			before = *current.Filesystem
		}
		changed, err := change(current, record)
		if err == nil && s.update != nil && changed.Filesystem != nil {
			s.update(before, changed.Filesystem)
		}
		return changed, err
	}, options)
}

// clearingStore is a partialStore that clears the boot volume group of a
// Filesystem a repeated add with none finds, where the contract has it keep
// another machine's.
type clearingStore struct {
	partialStore
}

func (s clearingStore) AddFilesystem(ctx context.Context, addition storage.FilesystemAddition) (storage.FilesystemAdded, error) {
	added, err := s.partialStore.AddFilesystem(ctx, addition)
	if err != nil || added.Created || addition.Record.BootVolumeGroup != nil || added.Resource.Filesystem.BootVolumeGroup == nil {
		return added, err
	}
	id := added.Resource.ID()
	added.Resource, err = s.UpdateStorage(ctx, storage.StorageRef{ID: &id}, addition.Now, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		current.Filesystem.BootVolumeGroup = nil
		return current, nil
	}, storage.UpdateStorageOptions{})
	return added, err
}

// queryStore is a partialStore that answers queries by query.
type queryStore struct {
	partialStore
	query func(partialStore, context.Context, storage.PathQuery) (storage.PathQueryResult, error)
}

func (s queryStore) QueryPaths(ctx context.Context, query storage.PathQuery) (storage.PathQueryResult, error) {
	return s.query(s.partialStore, ctx, query)
}

// tagStore is a partialStore whose tag pages asked to leave out Varve's own
// paths are as keys and values, each nil for no change, leave them.
type tagStore struct {
	partialStore
	keys   func(*storage.TagKeyPage) error
	values func(*storage.TagValuePage) error
}

func (s tagStore) ListTagKeyPage(ctx context.Context, query storage.TagListQuery) (storage.TagKeyPage, error) {
	page, err := s.partialStore.ListTagKeyPage(ctx, query)
	if err == nil && query.LeaveOutOwn && s.keys != nil {
		err = s.keys(&page)
	}
	return page, err
}

func (s tagStore) ListTagValuePage(ctx context.Context, key string, query storage.TagListQuery) (storage.TagValuePage, error) {
	page, err := s.partialStore.ListTagValuePage(ctx, key, query)
	if err == nil && query.LeaveOutOwn && s.values != nil {
		err = s.values(&page)
	}
	return page, err
}

// openTags opens a new tagStore.
func openTags(keys func(*storage.TagKeyPage) error, values func(*storage.TagValuePage) error) testrecord.Open {
	return func(t *testing.T) testrecord.Store { return tagStore{openPartial(t), keys, values} }
}

// openPartial opens a new partialStore.
func openPartial(t *testing.T) partialStore {
	t.Helper()
	dir := t.TempDir()
	store, err := sqlite.Open(t.Context(), filepath.Join(dir, "varve.db"))
	if err != nil {
		t.Fatalf("Open = %v", err)
	}
	store.SetListingHome(dir)
	t.Cleanup(func() { _ = store.Close() })
	return partialStore{Store: store}
}

// openBroken opens a new brokenStore.
func openBroken(add func(*storage.FilesystemAddition), update func(storage.FilesystemRecord, *storage.FilesystemRecord)) testrecord.Open {
	return func(t *testing.T) testrecord.Store { return brokenStore{openPartial(t), add, update} }
}

// openWithoutRead opens a new partialStore that lacks one read of a
// machine's paths.
func openWithoutRead(read string) testrecord.Open {
	return func(t *testing.T) testrecord.Store {
		store := openPartial(t)
		store.machineRead = read
		return store
	}
}

// openMistaken opens a new queryStore that answers the groups of a query
// with a condition checked row by row without their members, and its page
// and total as spoil leaves them.
func openMistaken(spoil func(*storage.PathQueryResult)) testrecord.Open {
	return func(t *testing.T) testrecord.Store {
		return queryStore{openPartial(t), func(s partialStore, ctx context.Context, query storage.PathQuery) (storage.PathQueryResult, error) {
			if len(query.GroupKeys) == 0 && !query.Summary || storage.UnselectedCondition(query.Filter.Condition) == nil {
				return s.QueryPaths(ctx, query)
			}
			query.GroupKeys, query.GroupAttributes, query.GroupUnfilteredKeys, query.Summary = nil, nil, nil, false
			result, err := s.QueryPaths(ctx, query)
			spoil(&result)
			return result, err
		}}
	}
}

// TestRunSkipsWhatTheStoreLacks runs the suite on a store that lacks
// everything a store may lack and says so: it passes, having skipped these
// and no more, and run the whole core and no other rule. Any other rule
// that skips has to be written here, and a rule added, dropped or taken out
// of the core counted: this is the one count of the core.
func TestRunSkipsWhatTheStoreLacks(t *testing.T) {
	result := testrecord.Run(t, func(t *testing.T) testrecord.Store { return openPartial(t) }, everyLack...)

	want := []string{
		"Filesystems/Order/Locators",
		"Filesystems/ReadsAgree/Locators",
		"Machines/OwnMachineCreated",
		"Metadata/Machine",
		"Metadata/TagPages/ListTagKeyPage/LeaveOutOwn",
		"Metadata/TagPages/ListTagValuePage/LeaveOutOwn",
		"Queries/Groups/Filtered",
		"Queries/Groups/UnfilteredCondition",
		"Queries/Groups/UnfilteredTagsAndCondition",
		"Queries/Path",
	}
	if !slices.Equal(result.Skipped, want) {
		t.Errorf("skipped =\n%s\nwant\n%s", strings.Join(result.Skipped, "\n"), strings.Join(want, "\n"))
	}
	const core = 142
	ran := core
	if storagepath.NativeWindows {
		ran-- // Status/PlaceWithoutAnAddress
	}
	// Of the names skipped, a rule is a group and its name, and a part of one
	// has more.
	skipped := 0
	for _, name := range want {
		if strings.Count(name, "/") == 1 {
			skipped++
		}
	}
	if result.Ran != ran || result.SkippedRules != skipped || testrecord.CoreSize != core {
		t.Errorf("%d rules ran and %d were skipped, of a core of %d, want %d, %d and %d", result.Ran, result.SkippedRules, testrecord.CoreSize, ran, skipped, core)
	}
}

// childLimit is how long a child of this binary may run before it ends
// itself, saying where it was, and childKill how long before it is killed.
const (
	childLimit = 2 * time.Minute
	childKill  = childLimit + 15*time.Second
)

// child is the environment variable set in a child that runChild runs.
const child = "TESTRECORD_TEST_CHILD"

// runChild runs the tests pattern selects in a child of this binary, with
// env set, and returns its output and how it ended. The child's temporary
// files are in a folder of its own, removed when t ends however the child
// did, and a child still running after childKill, or when t ends, is killed.
func runChild(t *testing.T, pattern, env string) ([]byte, error) {
	t.Helper()
	// Not t.TempDir, whose long name the child's own folders would repeat.
	folder, err := os.MkdirTemp("", "testrecord")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(folder); err != nil {
			t.Errorf("remove the child's folder: %v", err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), childKill)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run="+pattern, "-test.count=1", "-test.v", "-test.timeout="+childLimit.String())
	command.WaitDelay = 5 * time.Second
	command.Env = append(os.Environ(), env, "TMPDIR="+folder, "TMP="+folder, "TEMP="+folder)
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("the child was killed: %v\n%s", ctx.Err(), output)
	}
	return output, err
}

// TestRunFailsWhatTheStoreDoesNotDeclare runs part of the suite on a store
// that lacks more than it declares, or answers otherwise than the contract
// states whatever it declares, and finds the rules that need it failed and
// no other; and with a rule of the suite changed so that a rule of the core
// is skipped or left out. Each run fails its test, so it is made in a child
// of this binary, which runs the same subtest.
func TestRunFailsWhatTheStoreDoesNotDeclare(t *testing.T) {
	without := func(undeclared testrecord.Lack) []testrecord.Lack {
		return slices.DeleteFunc(slices.Clone(everyLack), func(lack testrecord.Lack) bool { return lack == undeclared })
	}
	partial := func(t *testing.T) testrecord.Store { return openPartial(t) }
	for _, test := range []struct {
		name  string
		open  testrecord.Open
		lacks []testrecord.Lack
		// change is a change to the suite's rules (testrecord.RunChanged),
		// "" for none.
		change string
		// rules are the suite's rules the child runs.
		rules string
		// failed are those that fail, and says a line of the output.
		failed []string
		says   string
	}{
		{
			name:   "OwnMachine",
			open:   partial,
			lacks:  without(testrecord.NoOwnMachine),
			rules:  "Machines",
			failed: []string{"Machines/OwnMachineCreated", "Machines/ReadsAgree", "Machines/Update"},
			says:   "AddFilesystem(file:///mnt/a) = the store lacks this",
		},
		{
			name:   "MachinePathReads",
			open:   partial,
			lacks:  without(testrecord.NoMachinePathReads),
			rules:  "Metadata",
			failed: []string{"Metadata/Machine"},
			says:   "GetMetadataState of the machine's root = ",
		},
		{
			name:   "WithoutGetRegisteredPath",
			open:   openWithoutRead("GetRegisteredPath"),
			lacks:  without(testrecord.NoMachinePathReads),
			rules:  "Metadata",
			failed: []string{"Metadata/Machine"},
			says:   "GetRegisteredPath of the machine's root = ",
		},
		{
			name:   "WithoutGetMetadataState",
			open:   openWithoutRead("GetMetadataState"),
			lacks:  without(testrecord.NoMachinePathReads),
			rules:  "Metadata",
			failed: []string{"Metadata/Machine"},
			says:   "GetMetadataState of the machine's root = ",
		},
		{
			name:   "WithoutNearestRegisteredAncestor",
			open:   openWithoutRead("NearestRegisteredAncestor"),
			lacks:  without(testrecord.NoMachinePathReads),
			rules:  "Metadata",
			failed: []string{"Metadata/Machine"},
			says:   `NearestRegisteredAncestor on the machine = ("", the store lacks this), want its root`,
		},
		{
			name:   "WithoutListTagsForPaths",
			open:   openWithoutRead("ListTagsForPaths"),
			lacks:  without(testrecord.NoMachinePathReads),
			rules:  "Metadata",
			failed: []string{"Metadata/Machine"},
			says:   "ListTagsForPaths of the machine's root = (null, the store lacks this), want team=ops",
		},
		{
			name:   "TagPagesWithoutOwn",
			open:   partial,
			lacks:  without(testrecord.NoTagPagesWithoutOwn),
			rules:  "Metadata",
			failed: []string{"Metadata/TagPages"},
			says:   "ListTagKeyPage = the store lacks this",
		},
		{
			name:   "TagKeysWithoutOwnRefused",
			open:   openTags(func(*storage.TagKeyPage) error { return errLacking }, nil),
			lacks:  everyLack,
			rules:  "Metadata",
			failed: []string{"Metadata/TagPages"},
			says:   "ListTagKeyPage with LeaveOutOwn and nothing of Varve's own = the store lacks this",
		},
		{
			name:   "TagValuesWithoutOwnRefused",
			open:   openTags(nil, func(*storage.TagValuePage) error { return errLacking }),
			lacks:  everyLack,
			rules:  "Metadata",
			failed: []string{"Metadata/TagPages"},
			says:   "ListTagValuePage with LeaveOutOwn and nothing of Varve's own = the store lacks this",
		},
		{
			name:   "TagKeysWithoutOwnEmpty",
			open:   openTags(func(page *storage.TagKeyPage) error { *page = storage.TagKeyPage{}; return nil }, nil),
			lacks:  everyLack,
			rules:  "Metadata",
			failed: []string{"Metadata/TagPages"},
			says:   "ListTagKeyPage with LeaveOutOwn and nothing of Varve's own by 2: a page has 0 rows of total 0, more false; want 1 to 2 of 4 while more follow\n",
		},
		{
			name:   "TagValuesWithoutOwnEmpty",
			open:   openTags(nil, func(page *storage.TagValuePage) error { *page = storage.TagValuePage{}; return nil }),
			lacks:  everyLack,
			rules:  "Metadata",
			failed: []string{"Metadata/TagPages"},
			says:   "ListTagValuePage with LeaveOutOwn and nothing of Varve's own by 2: a page has 0 rows of total 0, more false; want 1 to 2 of 3 while more follow\n",
		},
		{
			name:   "TagKeyWithoutOwnDropped",
			open:   openTags(func(page *storage.TagKeyPage) error { page.Items = page.Items[1:]; return nil }, nil),
			lacks:  everyLack,
			rules:  "Metadata",
			failed: []string{"Metadata/TagPages"},
			says:   "ListTagKeyPage with LeaveOutOwn and nothing of Varve's own =\n        [{\"Key\":\"own\",\"PathCount\":1,\"ValueCount\":1},{\"Key\":\"team\",\"PathCount\":4,\"ValueCount\":3}]\n",
		},
		{
			name:   "QueryByPath",
			open:   partial,
			lacks:  without(testrecord.NoQueryByPath),
			rules:  "Queries",
			failed: []string{"Queries/Path"},
			says: "the store declares [NoOwnMachine NoMachinePathReads NoTagPagesWithoutOwn NoGroupsUnderCondition]; 8 rules ran and 0 were skipped; 3 rules or parts of rules skipped: " +
				"Queries/Groups/Filtered, Queries/Groups/UnfilteredCondition, Queries/Groups/UnfilteredTagsAndCondition\n",
		},
		{
			name:   "GroupsUnderCondition",
			open:   partial,
			lacks:  without(testrecord.NoGroupsUnderCondition),
			rules:  "Queries",
			failed: []string{"Queries/Groups"},
			says:   "QueryPaths = the store lacks this",
		},
		{
			name: "GroupsUnderASelectedCondition",
			open: func(t *testing.T) testrecord.Store {
				return queryStore{openPartial(t), func(s partialStore, ctx context.Context, query storage.PathQuery) (storage.PathQueryResult, error) {
					if len(query.GroupKeys) > 0 && query.Filter.Condition != nil {
						return storage.PathQueryResult{}, errLacking
					}
					return s.QueryPaths(ctx, query)
				}}
			},
			lacks:  everyLack,
			rules:  "Queries",
			failed: []string{"Queries/Groups"},
			says:   "QueryPaths = the store lacks this",
		},
		{
			name:   "NoPageUnderCondition",
			open:   openMistaken(func(result *storage.PathQueryResult) { *result = storage.PathQueryResult{} }),
			lacks:  everyLack,
			rules:  "Queries",
			failed: []string{"Queries/Groups"},
			says:   "Filtered page =\n        []\n",
		},
		{
			name:   "WrongTotalUnderCondition",
			open:   openMistaken(func(result *storage.PathQueryResult) { result.Total++ }),
			lacks:  everyLack,
			rules:  "Queries",
			failed: []string{"Queries/Groups"},
			says:   "UnfilteredCondition: total 3 with inventories in use null, want 2 and none",
		},
		{
			name:   "FolderNotRegistered",
			open:   openBroken(func(addition *storage.FilesystemAddition) { addition.Folder = "" }, nil),
			lacks:  everyLack,
			rules:  "Filesystems",
			failed: []string{"Filesystems/Folder"},
			says:   "want work/data registered with a key",
		},
		{
			name:   "VolumeIDNotKept",
			open:   openBroken(func(addition *storage.FilesystemAddition) { addition.Record.VolumeID = nil }, nil),
			lacks:  everyLack,
			rules:  "Filesystems",
			failed: []string{"Filesystems/ReadsAgree"},
			says:   "GetFilesystemByID =\n",
		},
		{
			name:   "BootVolumeGroupNotKept",
			open:   openBroken(func(addition *storage.FilesystemAddition) { addition.Record.BootVolumeGroup = nil }, nil),
			lacks:  everyLack,
			rules:  "Filesystems",
			failed: []string{"Filesystems/BootVolumeGroup", "Filesystems/RepeatOnAnotherMachine", "Filesystems/BootVolumeGroupElsewhere", "Filesystems/PlacementCheckElsewhere"},
			says:   "GetFilesystemByID group =\n        null\n",
		},
		{
			// Without the marker, a repeat that gives the recorded group or none
			// leaves the Filesystem it finds as it is.
			name: "RepeatLeavesTheFilesystem",
			open: openBroken(func(addition *storage.FilesystemAddition) {
				judge := addition.Judge
				addition.Judge = func(recorded *storage.Resource, named storage.FilesystemByID) (bool, error) {
					_, err := judge(recorded, named)
					return false, err
				}
			}, nil),
			lacks:  everyLack,
			rules:  "Filesystems",
			failed: []string{"Filesystems/AddAtARecordedPlace", "Filesystems/BootVolumeGroup", "Filesystems/RepeatOnAnotherMachine"},
			says:   "want slug disk and marker expected true",
		},
		{
			name:   "RepeatClearsTheGroup",
			open:   func(t *testing.T) testrecord.Store { return clearingStore{openPartial(t)} },
			lacks:  everyLack,
			rules:  "Filesystems",
			failed: []string{"Filesystems/BootVolumeGroup", "Filesystems/RepeatOnAnotherMachine", "Filesystems/BootVolumeGroupElsewhere"},
			says:   `"MarkerExpected":true,"BootVolumeGroup":null`,
		},
		{
			name: "MoveNotWritten",
			open: openBroken(nil, func(before storage.FilesystemRecord, changed *storage.FilesystemRecord) {
				changed.CurrentLocator, changed.DeclaredLocator = before.CurrentLocator, before.DeclaredLocator
			}),
			lacks:  everyLack,
			rules:  "Filesystems",
			failed: []string{"Filesystems/AddAfterAMove"},
			says:   "AddFilesystem at the place left = ",
		},
		{
			name: "MarkerNotWritten",
			open: openBroken(nil, func(before storage.FilesystemRecord, changed *storage.FilesystemRecord) {
				changed.MarkerExpected = before.MarkerExpected
			}),
			lacks:  everyLack,
			rules:  "Filesystems",
			failed: []string{"Filesystems/AddAfterAMove"},
			says:   "the moved Filesystem that requires its marker =\n",
		},
		{
			name:   "CoreRuleSkipped",
			open:   partial,
			lacks:  everyLack,
			change: testrecord.SkipCoreRule,
			rules:  "Machines",
			failed: []string{"Machines/ReadsOfNone"},
			says:   "Machines/ReadsOfNone is in the suite's core, which no lack skips: the store declares NoQueryByPath",
		},
		{
			name:   "CorePartSkipped",
			open:   partial,
			lacks:  everyLack,
			change: testrecord.SkipCorePart,
			rules:  "Machines",
			failed: []string{"Machines/ReadsOfNone"},
			says:   "Machines/ReadsOfNone/Part is in the suite's core, which no lack skips: the store declares NoQueryByPath",
		},
		{
			name:   "CoreRuleLeftOut",
			open:   partial,
			lacks:  everyLack,
			change: testrecord.SilentCoreRule,
			rules:  "Machines",
			says:   "the run is below the suite's core: Machines/ReadsOfNone did not run",
		},
		{
			name:   "UnlistedNonCoreRule",
			open:   partial,
			lacks:  everyLack,
			change: testrecord.UnlistedNonCoreRule,
			rules:  "Machines",
			says:   "Machines/ReadsOfNone is outside the suite's core, which only the known skippable rules may be",
		},
		{
			name:   "OwnMachineRefused",
			open:   func(t *testing.T) testrecord.Store { return refusingStore{openPartial(t)} },
			lacks:  everyLack,
			rules:  "Machines",
			failed: []string{"Machines/ReadsOfNone", "Machines/ReadsAgree", "Machines/Update"},
			says:   "GetRecordMachine of a record with a machine = (null, the store lacks this), want (nil, nil)",
		},
		{
			name:  "UnknownLack",
			open:  partial,
			lacks: []testrecord.Lack{99},
			rules: "Machines",
			says:  "Lack(99) is not a lack the suite knows",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if os.Getenv(child) != "" {
				if test.change != "" {
					testrecord.RunChanged(t, test.change, test.open, test.lacks...)
				} else {
					testrecord.Run(t, test.open, test.lacks...)
				}
				return
			}

			pattern := "^" + strings.ReplaceAll(t.Name(), "/", "$/^") + "$/^" + test.rules + "$"
			output, err := runChild(t, pattern, child+"=1")
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("the child = %v, want its tests failed\n%s", err, output)
			}

			var failed []string
			for _, match := range regexp.MustCompile(`(?m)^ *--- FAIL: `+t.Name()+`/([^/ ]+/[^/ ]+) `).FindAllSubmatch(output, -1) {
				failed = append(failed, string(match[1]))
			}
			if !slices.Equal(failed, test.failed) || !strings.Contains(string(output), test.says) {
				t.Errorf("failed = %q, want %q and the output to say %q\n%s", failed, test.failed, test.says, output)
			}
		})
	}
}

// TestRunPassesShorterTagPages runs the tag pages' rule on a store that,
// only when asked to leave out Varve's own paths, ends each page of more
// than one item an item early and says that more follow. The contract
// allows it (storage.TagListQuery's Limit is the most a page holds), and
// the pages together are the same list with the same total, so the rule
// passes. The run is made in a child, as the failing ones are, to select
// the rule.
func TestRunPassesShorterTagPages(t *testing.T) {
	if os.Getenv(child) != "" {
		testrecord.Run(t, openTags(func(page *storage.TagKeyPage) error {
			if last := len(page.Items) - 1; last > 0 {
				page.Items, page.HasMore = page.Items[:last], true
			}
			return nil
		}, func(page *storage.TagValuePage) error {
			if last := len(page.Items) - 1; last > 0 {
				page.Items, page.HasMore = page.Items[:last], true
			}
			return nil
		}), everyLack...)
		return
	}

	output, err := runChild(t, "^"+t.Name()+"$/^Metadata$/^TagPages$", child+"=1")
	if err != nil {
		t.Fatalf("the child = %v, want its tests passed\n%s", err, output)
	}
	for _, list := range []string{"ListTagKeyPage", "ListTagValuePage"} {
		if passed := "--- PASS: " + t.Name() + "/Metadata/TagPages/" + list + "/NothingOwn "; !strings.Contains(string(output), passed) {
			t.Errorf("the child did not say %q\n%s", passed, output)
		}
	}
}
