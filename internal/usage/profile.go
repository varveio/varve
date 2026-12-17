// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"time"
	"unicode/utf8"
)

// ProfileVersion is the version of Profile that BuildFigures writes. A
// change to what a field means, or a field taken away, takes a new version;
// a reader takes a profile of another version as absent.
const ProfileVersion = 3

// ProfileProducer names Varve's own builder of profiles (BuildFigures)
// beside the profile, so that one another producer stores can be told
// apart from it.
const ProfileProducer = "varve"

// Profile describes every object at or under one registered path of a
// Bucket, its registered paths below included: the whole subtree. It holds
// counts by size, extension, month, storage class and immediate child
// folder, and never the name of an object. Tags, and the share of the
// objects a description covers, are left out: they follow from the own
// figures of the registered paths and their tags when read.
//
// Every figure given beside a name is whole: all the objects of that size
// band, extension, month, class or folder under the path. Every list is in
// a fixed order, so the same listing and registered paths give the same
// profile however the listing was read.
type Profile struct {
	// Reference is the end of the listing, which Ages and Months are
	// counted against.
	Reference time.Time `json:"reference"`

	// Total is every object of the subtree. Its newest time is null when
	// an object has none, as a refresh's aggregate time is.
	Total ProfileMeasure `json:"total"`

	// FolderMarkers counts the folder markers (FolderMarker) among Total.
	FolderMarkers int64 `json:"folder_markers"`

	// Direct is the objects directly in the path, as a usage report's
	// Bucket direct figures count them (BucketDirect): those whose key has
	// no "/" after the path, the path's own key included, and each object
	// whose key is a child folder's own when nothing else is under it. It
	// is whole unless Children is capped: a folder left unnamed may be one
	// such object.
	Direct ProfileDirect `json:"direct"`

	// Sizes counts the objects of known length by the size bands of a
	// usage report (Result.Sizes), every band in order, empty ones
	// included.
	Sizes []ProfileGroup `json:"sizes"`

	// Ages counts the objects by the time from their modification to
	// Reference, by the age bands of a usage report (Result.Ages), every
	// band in order, unknown and future included.
	Ages []ProfileGroup `json:"ages"`

	// Extensions counts the objects by extension, as Result.Types does:
	// the leading ones by bytes, and the rest in Other. Past 8,192
	// extensions under the path it keeps those first by a fixed order:
	// names with a letter before names of digits alone, then shorter
	// first, then in byte order.
	Extensions ProfileRollup `json:"extensions"`

	// Months counts the objects modified at or before Reference by the
	// calendar month in UTC of their modification, labeled YYYY-MM,
	// oldest first.
	Months []ProfileGroup `json:"months"`

	// Classes counts the objects by storage class, most bytes first.
	Classes []ProfileClass `json:"classes"`

	// Children are the immediate child folders of the path.
	Children ProfileChildren `json:"children"`

	// Coverage says whether the listing read for the profile left
	// something out, and how many objects lack a length or a time.
	Coverage ProfileCoverage `json:"coverage"`

	// Name layouts of the subtree's keys go here, as "layouts", in a later
	// version of the profile. This version has none.
}

// ProfileCount is a number of objects, the sum of their known lengths,
// and how many of them have no recorded length.
type ProfileCount struct {
	Files        int64 `json:"files"`
	Bytes        int64 `json:"bytes"`
	UnsizedFiles int64 `json:"unsized_files"`
}

// ProfileDirect is a ProfileCount with its split by storage class.
type ProfileDirect struct {
	ProfileCount
	Classes []ProfileClass `json:"classes"`
}

// ProfileMeasure is a ProfileCount with the newest modification time of
// its objects: null when it holds none, or one without a time.
type ProfileMeasure struct {
	ProfileCount
	LastModifiedAt *time.Time `json:"last_modified_at"`
}

// ProfileGroup is one labeled row of a breakdown.
type ProfileGroup struct {
	Label        string `json:"label"`
	Files        int64  `json:"files"`
	Bytes        int64  `json:"bytes"`
	UnsizedFiles int64  `json:"unsized_files,omitempty"`
}

// ProfileRollup is a breakdown too long to list: Top and Other sum to the
// total. Distinct counts the groups kept. Capped says some groups were not
// kept, by a rule that does not depend on their size: Distinct is then a
// lower bound, and Other may hold a group larger than one in Top. A
// group in Top always has its whole figures.
type ProfileRollup struct {
	Top      []ProfileGroup `json:"top"`
	Other    ProfileCount   `json:"other"`
	Distinct int            `json:"distinct"`
	Capped   bool           `json:"capped"`
}

// ProfileClass is the objects of one storage class, "" for objects the
// listing names none for. BillableBytes counts each object of known length
// as at least MinimumBytes, the least the provider bills for one object of
// the class, and FilesAtMinimum the objects smaller than that.
type ProfileClass struct {
	StorageClass   string `json:"storage_class"`
	Files          int64  `json:"files"`
	Bytes          int64  `json:"bytes"`
	UnsizedFiles   int64  `json:"unsized_files"`
	BillableBytes  int64  `json:"billable_bytes"`
	FilesAtMinimum int64  `json:"files_at_minimum"`
	MinimumBytes   int64  `json:"minimum_bytes"`
}

// ProfileChildren are the immediate child folders of a path, each named
// relative to it with its trailing "/", as a usage report's Bucket
// children are (a folder that holds only the object at its own key is in
// Direct): the 256 leading ones by bytes in Top, and the rest, with the
// objects directly in the path left out, added up in Other. Folders counts
// them all, and a folder in Top has its whole figures. Capped is never set
// by this build, which counts every folder exactly; a profile an earlier
// build stored may have it.
type ProfileChildren struct {
	Top     []ProfileChild `json:"top"`
	Other   ProfileCount   `json:"other"`
	Folders int64          `json:"folders"`
	Capped  bool           `json:"capped"`
}

// ProfileChild is one immediate child folder and every object under it,
// by storage class too, with how many of them are folder markers. Exact
// says an object has the folder's own key.
// NameBytes holds the name's bytes when they are not valid UTF-8, which
// JSON cannot carry in Name; Key gives the name either way.
type ProfileChild struct {
	Name      string `json:"name"`
	NameBytes []byte `json:"name_bytes,omitempty"`
	ProfileMeasure
	FolderMarkers int64          `json:"folder_markers"`
	Exact         bool           `json:"exact"`
	Classes       []ProfileClass `json:"classes"`
}

// Key is the child's name, byte for byte.
func (child ProfileChild) Key() string {
	if child.NameBytes != nil {
		return string(child.NameBytes)
	}
	return child.Name
}

// profileChildName is a ProfileChild named name: in Name, and in
// NameBytes as well where name is not valid UTF-8.
func profileChildName(name string) ProfileChild {
	child := ProfileChild{Name: name}
	if !utf8.ValidString(name) {
		child.NameBytes = []byte(name)
	}
	return child
}

// ProfileCoverage is "full" when the listing the profile was counted from
// left nothing out, and "truncated" when it did, every count then being a
// lower bound; with the objects counted that have no length, and no
// modification time, and the entries the whole listing could not read.
type ProfileCoverage struct {
	State         string `json:"state"`
	UnsizedFiles  int64  `json:"unsized_files"`
	UndatedFiles  int64  `json:"undated_files"`
	UnreadEntries int64  `json:"unread_entries"`
}
