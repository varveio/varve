// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"maps"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// TestMarkUnreadChildren marks the child rows a live read could not read
// (issue #14), at every level, and keeps the issue a row already has.
func TestMarkUnreadChildren(t *testing.T) {
	children := []SummaryChild{
		{Path: "data/locked"},
		{Path: "data/mount", Issue: new(storage.EntryIssueNestedMount)},
		{Path: "data/open", Children: []SummaryChild{{Path: "data/open/deep"}, {Path: "data/open/fine"}}},
	}
	markUnreadChildren(children, map[string]storage.EntryIssue{
		"data/locked":    storage.EntryIssuePermissionDenied,
		"data/mount":     storage.EntryIssueIOError,
		"data/open/deep": storage.EntryIssueIOError,
	})

	issues := map[string]storage.EntryIssue{}
	var walk func([]SummaryChild)
	walk = func(rows []SummaryChild) {
		for _, row := range rows {
			if row.Issue != nil {
				issues[row.Path] = *row.Issue
			}
			walk(row.Children)
		}
	}
	walk(children)
	want := map[string]storage.EntryIssue{
		"data/locked":    storage.EntryIssuePermissionDenied,
		"data/mount":     storage.EntryIssueNestedMount,
		"data/open/deep": storage.EntryIssueIOError,
	}
	if !maps.Equal(issues, want) {
		t.Errorf("issues = %v; want %v", issues, want)
	}
}
