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
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/testrecord"
)

// everyLack is every lack there is.
var everyLack = []testrecord.Lack{
	testrecord.NoOwnMachine,
}

// errLacking is what partialStore answers for what it lacks.
var errLacking = apierr.New(apierr.CodeNotImplemented, "the store lacks this", nil)

// partialStore is the SQLite store without what everyLack names. It refuses
// each write that would create the record's own machine.
type partialStore struct {
	*sqlite.Store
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
	}
	if !slices.Equal(result.Skipped, want) {
		t.Errorf("skipped =\n%s\nwant\n%s", strings.Join(result.Skipped, "\n"), strings.Join(want, "\n"))
	}
	const core = 150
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
			failed: []string{"Filesystems/ReadsAgree", "Filesystems/RepeatRecordsAVolume"},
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
			failed: []string{"Filesystems/AddAtARecordedPlace", "Filesystems/BootVolumeGroup", "Filesystems/RepeatOnAnotherMachine", "Filesystems/RepeatRecordsAVolume"},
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
			says:   "Machines/ReadsOfNone is in the suite's core, which no lack skips: the store declares NoOwnMachine",
		},
		{
			name:   "CorePartSkipped",
			open:   partial,
			lacks:  everyLack,
			change: testrecord.SkipCorePart,
			rules:  "Machines",
			failed: []string{"Machines/ReadsOfNone"},
			says:   "Machines/ReadsOfNone/Part is in the suite's core, which no lack skips: the store declares NoOwnMachine",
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
