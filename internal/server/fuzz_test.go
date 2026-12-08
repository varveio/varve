// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
	"time"
	"unicode/utf8"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// FuzzDecodeCursor reads any text as each cursor a client returns, and
// encodes any fingerprint and key. A cursor is accepted only in the
// encoder's own spelling; a path cursor a query accepts ends at a valid
// path of a storage, and a list cursor at a key the list issues. Every
// cursor the encoder writes for UTF-8 members reads back as those members.
func FuzzDecodeCursor(f *testing.F) {
	fingerprint := listRequest{Operation: "listPaths", Limit: 1}.fingerprint()
	slugs := fuzzSlugList.fingerprint()
	number := int64(42)
	stamp := "2026-11-01T00:00:00Z"
	for _, raw := range []string{
		*encodeCursor(listCursor{Fingerprint: fingerprint, After: "atlas/runs"}),
		*encodeCursor(listCursor{Fingerprint: slugs, After: "work"}),
		*encodeCursor(listCursor{Fingerprint: slugs, After: "Work"}),
		*encodeCursor(tagListCursor{Fingerprint: fingerprint, After: "ops"}),
		*encodeCursor(pathCursor{Fingerprint: fingerprint, StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Path: "atlas", Number: &number}),
		*encodeCursor(pathCursor{Fingerprint: fingerprint, StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Path: "a/b", Time: &stamp}),
		"", "x", "next",
	} {
		f.Add(raw, fingerprint, "atlas")
	}
	issued := *encodeCursor(listCursor{Fingerprint: fingerprint, After: "atlas/runs"})
	for _, raw := range []string{issued + "A", issued[:len(issued)-2], issued + "\n", issued[:8] + "\r\n" + issued[8:]} {
		f.Add(raw, fingerprint, "")
	}

	f.Fuzz(func(t *testing.T, raw, fingerprint, after string) {
		checkCursorSpelling(t, raw, &listCursor{})
		checkCursorSpelling(t, raw, &tagListCursor{})
		checkCursorSpelling(t, raw, &pathCursor{})

		if cursor, _, err := decodePathCursor(&raw, time.Time{}); err == nil {
			for _, field := range []storage.PathQuerySortField{storage.PathQuerySortPath, storage.PathQuerySortRegisteredAt, storage.PathQuerySortSizeBytes} {
				query := pathQuery{fingerprint: fingerprint, request: storage.PathQuery{SortField: field}}
				if err := query.readCursor(*cursor); err != nil {
					continue
				}
				if query.request.AfterStorage == nil || !storagepath.Valid(*query.request.AfterStorage, query.request.AfterPath) {
					t.Fatalf("readCursor(%q) with sort %s ends at %v %q", raw, field, query.request.AfterStorage, query.request.AfterPath)
				}
			}
		}

		if key, err := fuzzSlugList.after(&raw); err == nil && !storage.ValidSlug(key) {
			t.Fatalf("after(%q) = %q, which the list never issues", raw, key)
		}

		if !utf8.ValidString(fingerprint) || !utf8.ValidString(after) {
			return
		}
		written := *encodeCursor(listCursor{Fingerprint: fingerprint, After: after})
		if len(written) > maxCursorLength {
			return
		}
		var read listCursor
		if !decodeCursor(written, &read) || read.Fingerprint != fingerprint || read.After != after {
			t.Fatalf("the cursor of (%q, %q) reads as %+v", fingerprint, after, read)
		}
	})
}

// fuzzSlugList is a list keyed by slug whose cursors FuzzDecodeCursor reads.
var fuzzSlugList = listRequest{Operation: "listStorage", Limit: 1}

// checkCursorSpelling requires a cursor decodeCursor accepts to be the
// one the encoder writes for what it decoded.
func checkCursorSpelling(t *testing.T, raw string, cursor any) {
	if !decodeCursor(raw, cursor) {
		return
	}
	if again := *encodeCursor(cursor); again != raw {
		t.Fatalf("decodeCursor accepted %q as %T, which encodes as %q", raw, cursor, again)
	}
}
