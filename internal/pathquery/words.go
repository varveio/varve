// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"fmt"

	"github.com/varveio/varve/internal/pathcond"
)

type fieldKind int

const (
	fieldTag fieldKind = iota
	fieldDirectTag
	fieldAttribute
	fieldPath
	fieldSize
	fieldFileSize
	fieldOnDisk
	fieldFiles
	fieldModified
	fieldRegistered
	fieldRefreshed
	fieldRefresh
	fieldAutomatic
	fieldRegistrationMethod
	fieldExt
)

// table is what a query's row is, which says the fields it reads.
type table int

const (
	// pathsTable is a paths query's: each row is a registered path.
	pathsTable table = iota
	// filesTable is a usage report's: each row is one file of a listing.
	filesTable
)

// builtin is what a reserved word names.
type builtin struct {
	kind  fieldKind
	ready bool
	// sort is the record's order by the field, "" for none.
	sort    pathcond.PathQuerySortField
	instead string
	// dashed is a word that spells its field with a dash.
	dashed bool
	// notPaths and notFiles refuse a ready word in the table that does
	// not read it, "" in one that does.
	notPaths, notFiles string
}

// builtins are the reserved words of a query, and what each names: the
// one table of them, which the parser, ParseSort and TagField read, for
// both tables, so a text names the same field wherever it is read. A
// word that is not ready is reserved for a later version; direct is read
// before the words are looked up. A response's name for a figure, and a
// word spelled with a dash, is refused with the word to write instead.
// No word holds a dot, so a key with one is never reserved.
var builtins = map[string]builtin{
	"path":                {kind: fieldPath, ready: true, sort: pathcond.PathQuerySortPath, notFiles: "path: is not read for files; the request's path says where to look"},
	"size":                {kind: fieldSize, ready: true, sort: pathcond.PathQuerySortShownBytes},
	"file_size":           {kind: fieldFileSize, ready: true, sort: pathcond.PathQuerySortSizeBytes},
	"on_disk":             {kind: fieldOnDisk, ready: true, sort: pathcond.PathQuerySortAllocatedBytes},
	"files":               {kind: fieldFiles, ready: true, sort: pathcond.PathQuerySortFileCount, notFiles: "files: counts a path's files; each row here is one file"},
	"modified":            {kind: fieldModified, ready: true, sort: pathcond.PathQuerySortModifiedAt},
	"registered":          {kind: fieldRegistered, ready: true, sort: pathcond.PathQuerySortRegisteredAt, notFiles: "registered: is of a registered path, not of a file; it is read in a paths query"},
	"refreshed":           {kind: fieldRefreshed, ready: true, sort: pathcond.PathQuerySortObservedAt, notFiles: "refreshed: is of a registered path, not of a file; it is read in a paths query"},
	"refresh":             {kind: fieldRefresh, ready: true, notFiles: "refresh: is of a registered path, not of a file; it is read in a paths query"},
	"automatic":           {kind: fieldAutomatic, ready: true, notFiles: "automatic: is of a registered path, not of a file; it is read in a paths query"},
	"registration_method": {kind: fieldRegistrationMethod, ready: true, notFiles: "registration_method: is of a registered path, not of a file; it is read in a paths query"},
	"ext":                 {kind: fieldExt, ready: true, notPaths: `ext: is a file's extension, read in a usage report's query; quote it, as "ext":…, for the tag`},
	"direct":              {},
	"cost":                {},
	"is":                  {},
	"has":                 {},

	"shown_bytes":      {instead: "size"},
	"size_bytes":       {instead: "file_size"},
	"allocated_bytes":  {instead: "on_disk"},
	"file_count":       {instead: "files"},
	"last_modified_at": {instead: "modified"},
	"registered_at":    {instead: "registered"},
	"observed_at":      {instead: "refreshed"},
	"file-size":        {instead: "file_size", dashed: true},
	"on-disk":          {instead: "on_disk", dashed: true},
}

// refusal is the word's refusal in a table that does not read it, "" in
// one that does.
func (word builtin) refusal(in table) string {
	if in == filesTable {
		return word.notFiles
	}

	return word.notPaths
}

// insteadOf is the refusal of a word a query does not take for a field it
// has, which points to the word for it.
func insteadOf(name, instead string, dashed bool) string {
	if dashed {
		return fmt.Sprintf("%s is written %s", name, instead)
	}

	return fmt.Sprintf("%s is the response's name; in a query write %s", name, instead)
}

// isSize reports whether a field is a count of bytes, or of files.
func (kind fieldKind) isSize() bool {
	return kind == fieldSize || kind == fieldFileSize || kind == fieldOnDisk || kind == fieldFiles
}

// isTime reports whether a field is a time.
func (kind fieldKind) isTime() bool {
	return kind == fieldModified || kind == fieldRegistered || kind == fieldRefreshed
}

// isTag reports whether a field is a tag's value, effective or direct.
func (kind fieldKind) isTag() bool {
	return kind == fieldTag || kind == fieldDirectTag
}
