// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"fmt"
	"slices"
	"testing"
)

// Lack is a part of the contract that a store does not keep, named to Run.
// The constants below are every one there is.
type Lack int

const (
	// NoOwnMachine is a store whose record never has a machine of its own.
	// GetRecordMachine answers nil and no error, and every Filesystem is on a
	// machine AddMachine added (storage.FilesystemAddition.Machine).
	// InventoryListingBinding of a Filesystem is a *storage.OtherMachineError.
	// The suite asserts each.
	//
	// It lacks UpdateRecordMachine, AddFilesystem without a machine and the
	// reads by a locator alone, GetFilesystemByLocator and
	// ListFilesystemLocators. It keeps all it is given of a Filesystem on
	// another machine, though storage.Service writes its boot volume group
	// alone there. A repeated AddFilesystem with no boot volume group keeps the
	// recorded one (storage.FilesystemAddition).
	NoOwnMachine Lack = iota + 1

	// NoMachinePathReads is a store that does not read a machine as the
	// root of its paths: GetRegisteredPath, GetMetadataState,
	// NearestRegisteredAncestor and ListTagsForPaths of a machine's ID, all
	// or any of them.
	NoMachinePathReads

	// NoTagPagesWithoutOwn is a store whose ListTagKeyPage and
	// ListTagValuePage cannot leave out the tags of Varve's own paths
	// (storage.TagListQuery.LeaveOutOwn) of a record that has such paths.
	// It still answers LeaveOutOwn of a record that has none, where there
	// is nothing to leave out: with equal listing contents and counts to
	// those without it, on pages that may end elsewhere, which the suite
	// asserts.
	NoTagPagesWithoutOwn

	// NoQueryByPath is a store whose QueryPaths does not take
	// storage.PathFilter.Path.
	NoQueryByPath

	// NoGroupsUnderCondition is a store whose QueryPaths answers no group
	// members (storage.PathQuery.GroupKeys and Summary) of a query with a
	// condition that is checked row by row (storage.UnselectedCondition).
	// It either refuses such a query, NOT_IMPLEMENTED, or answers its page
	// and total; the suite asserts these either way, of a refused query
	// asked again without its groups.
	NoGroupsUnderCondition
)

var lackNames = map[Lack]string{
	NoOwnMachine:           "NoOwnMachine",
	NoMachinePathReads:     "NoMachinePathReads",
	NoTagPagesWithoutOwn:   "NoTagPagesWithoutOwn",
	NoQueryByPath:          "NoQueryByPath",
	NoGroupsUnderCondition: "NoGroupsUnderCondition",
}

// String is the name of lack's constant.
func (lack Lack) String() string {
	if name, known := lackNames[lack]; known {
		return name
	}
	return fmt.Sprintf("Lack(%d)", int(lack))
}

// lacking reports whether the store declares lack.
func (s *suite) lacking(lack Lack) bool {
	return slices.Contains(s.lacks, lack)
}

// needs skips the rest of t when the store declares lack, and fails t when
// that would skip anything of the core.
func (s *suite) needs(t *testing.T, lack Lack) {
	t.Helper()
	if !s.lacking(lack) {
		return
	}
	name := s.nameOf(t)
	if s.skipsCore(name) {
		t.Fatalf("%s is in the suite's core, which no lack skips: the store declares %s", name, lack)
	}
	s.skipped = append(s.skipped, name)
	t.Skipf("the store declares %s", lack)
}

// skipPart reports whether the store declares lack, which a part of the
// rule t that is no subtest of its own needs, and shows that part as the
// skipped subtest name of t when it does. The caller then leaves it out.
func (s *suite) skipPart(t *testing.T, name string, lack Lack) bool {
	t.Helper()
	if !s.lacking(lack) {
		return false
	}
	t.Run(name, func(t *testing.T) { s.needs(t, lack) })
	return true
}
