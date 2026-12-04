// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/varveio/varve/internal/storage"
)

func TestUnreadableFolderHasIssueWithoutZeroSubtree(t *testing.T) {
	item, err := entryFromDomain(storage.Entry{
		Kind: storage.EntryKindDirectory, Issue: new(storage.EntryIssueError),
		Subtree: &storage.EntrySubtree{Files: 0, SizeBytes: new(int64(0))},
	}, false)
	if err != nil || item.Issue == nil || item.Subtree != nil {
		t.Fatalf("unreadable folder = %+v, %v", item, err)
	}
}
