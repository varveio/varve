// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"unicode/utf8"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

// StatusPlace identifies a path inside one storage.
type StatusPlace struct {
	StorageID extid.StorageID
	Path      string
}

// StatusRequest specifies which placement facts the status snapshot should read.
type StatusRequest struct {
	Place          *StatusPlace
	Machine        *MachineScope
	OwnMachinePath string
	Examples       *PathFilter
	ExampleTags    map[string][]string
}

// StatusCounts are the record's counts a status snapshot reads. Where
// NewerObservationStorageCount is above 0, StatusSnapshot.ExampleStorage
// names one such storage.
type StatusCounts struct {
	FilesystemCount              int64
	BucketCount                  int64
	RegisteredPathCount          int64
	NeverRefreshedPathCount      int64
	NewerObservationStorageCount int64
}

// StatusActivity counts the record's inventories by what their lister is
// doing.
type StatusActivity struct {
	PendingCount     int64
	RunningCount     int64
	CancelingCount   int64
	InterruptedCount int64
}

// StatusSnapshot holds the record's status facts from a single read transaction.
type StatusSnapshot struct {
	OwnMachine     *MachineRecord
	Counts         StatusCounts
	Activity       StatusActivity
	ExampleStorage *extid.StorageID
	Place          *StatusPlace
	Nearest        *StatusPlace
	NearestTags    []TagRecord
	StorageSlug    *string
	PlaceAddress   *string
	NearestAddress *string
	Examples       []PathRecord

	// ExampleTags holds the tags set on the examples and the paths above
	// them, keyed by their storage's public ID (extid.StorageID.String).
	ExampleTags       map[string][]TagRecord
	LocalExampleCount int
	MoreExamples      bool

	// ExamplesError is why the examples could not be read, while the
	// rest of the snapshot could. It is set only when
	// StatusRequest.Examples asked for examples.
	ExamplesError error
}

// MachineAddress is the machine address of path in filesystem, the
// Filesystem machine has at index, or nil when no spelling of it is valid
// UTF-8 and resolves back to it: an answer in JSON would replace the
// invalid bytes and name another path.
func MachineAddress(machine storagepath.Machine, index int, filesystem *FilesystemRecord, path string) *string {
	if path == "" {
		if root, ok := storagepath.LocatorMachinePath(filesystem.CurrentLocator); ok && utf8.ValidString(root) {
			return new(filesystem.Machine.Name + ":" + root)
		}
	}
	for _, spelling := range machine.Spellings(index, path) {
		if !utf8.ValidString(spelling) {
			continue
		}
		if placed, relative, ok := machine.Resolve(spelling); ok && placed == index && relative == path {
			return new(filesystem.Machine.Name + ":" + spelling)
		}
	}

	return nil
}
