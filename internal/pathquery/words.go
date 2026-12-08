// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"fmt"

	"github.com/varveio/varve/internal/storage"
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
)

// builtins are the reserved words of a query, and what each names: the
// one table of them, which the parser, ParseSort and TagField read. A
// word that is not ready is reserved for a later version; direct is read
// before the words are looked up. A response's name for a figure, and a
// word once spelled with a dash, is refused with the word to write
// instead. No word holds a dot, so a key with one is never reserved.
var builtins = map[string]struct {
	kind  fieldKind
	ready bool
	// sort is the record's order by the field, "" for none.
	sort    storage.PathQuerySortField
	instead string
	// dashed is a word the CLI once spelled with a dash.
	dashed bool
}{
	"path":       {kind: fieldPath, ready: true, sort: storage.PathQuerySortPath},
	"size":       {kind: fieldSize, ready: true, sort: storage.PathQuerySortShownBytes},
	"file_size":  {kind: fieldFileSize, ready: true, sort: storage.PathQuerySortSizeBytes},
	"on_disk":    {kind: fieldOnDisk, ready: true, sort: storage.PathQuerySortAllocatedBytes},
	"files":      {kind: fieldFiles, ready: true, sort: storage.PathQuerySortFileCount},
	"modified":   {kind: fieldModified, ready: true, sort: storage.PathQuerySortModifiedAt},
	"registered": {kind: fieldRegistered, ready: true, sort: storage.PathQuerySortRegisteredAt},
	"refreshed":  {kind: fieldRefreshed, ready: true, sort: storage.PathQuerySortObservedAt},
	"refresh":    {kind: fieldRefresh, ready: true},
	"direct":     {},
	"cost":       {},
	"is":         {},
	"has":        {},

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
