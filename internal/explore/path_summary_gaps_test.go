// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// TestFilesystemPatternsGaps gives the patterns of a path the coverage of
// that path: an inventory short of 13 unread entries alone is complete for a
// path none of them bears on, and counts those that do for any other.
func TestFilesystemPatternsGaps(t *testing.T) {
	const full, truncated = storage.InventoryCoverageFull, storage.InventoryCoverageTruncated
	for _, tc := range []struct {
		name     string
		coverage storage.InventoryCoverage
		unread   *int64
		gaps     FilesystemPatternsGaps
		want     storage.InventoryCoverage
		only     *int64
	}{
		{"none at the path", truncated, new(int64(13)), FilesystemPatternsGaps{ScopeUnread: new(int64(0))}, full, nil},
		{"two at the path", truncated, new(int64(13)), FilesystemPatternsGaps{ScopeUnread: new(int64(2))}, truncated, new(int64(2))},
		{"places not recorded", truncated, new(int64(13)), FilesystemPatternsGaps{}, truncated, new(int64(13))},
		{"another shortfall", truncated, nil, FilesystemPatternsGaps{ScopeUnread: new(int64(0))}, truncated, nil},
		{"none at the path, something left out", truncated, new(int64(13)), FilesystemPatternsGaps{ScopeUnread: new(int64(0)), Omitted: true}, truncated, nil},
		{"an unread entry the read met", full, nil, FilesystemPatternsGaps{Unread: 1}, truncated, new(int64(1))},
		{"complete", full, nil, FilesystemPatternsGaps{ScopeUnread: new(int64(0))}, full, nil},
	} {
		got := tc.gaps.apply(&storage.InventoryResult{Coverage: tc.coverage, UnreadEntriesOnly: tc.unread})
		if got.Coverage != tc.want || (got.UnreadEntriesOnly == nil) != (tc.only == nil) || tc.only != nil && *got.UnreadEntriesOnly != *tc.only {
			t.Errorf("%s: coverage %s with %v unread entries, want %s with %v", tc.name, got.Coverage, got.UnreadEntriesOnly, tc.want, tc.only)
		}
	}
}
