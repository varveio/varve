// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package listingread

import (
	"errors"
	"os"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
)

// TestLiveUsageDoesNotWalkANestedMount reads the host's /dev/shm, a
// mount below /dev, holding a file: the read answers, without an error,
// that the folder is a nested mount, and counts nothing below it. The
// test is skipped where the host has no such mount or it cannot be
// written.
func TestLiveUsageDoesNotWalkANestedMount(t *testing.T) {
	if !swathtest.OtherDevices(t, "/dev", "/dev/shm") {
		t.Skip("the host has no /dev/shm mount below /dev")
	}
	below, err := os.CreateTemp("/dev/shm", "varve-live-")
	if err != nil {
		t.Skipf("a file on /dev/shm: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(below.Name()) })
	_, err = below.WriteString("below the mount")
	if err := errors.Join(err, below.Close()); err != nil {
		t.Fatal(err)
	}
	root, err := localfs.OpenDirectory(t.Context(), "/dev")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	input := usage.Request{Scope: "shm/", ChildDepth: 1, TopChildren: 10, FilesystemMeasures: true}
	result, facts, err := newLiveReads(t.TempDir()).LiveUsage(t.Context(), root, id, "shm", input, 0)
	if err != nil {
		t.Fatalf("live usage of the mount = %v, want an answer", err)
	}
	var issue storage.EntryIssue
	if facts.Issue != nil {
		issue = *facts.Issue
	}
	if issue != storage.EntryIssueNestedMount {
		t.Errorf("issue = %q, want %q", issue, storage.EntryIssueNestedMount)
	}
	if result.Scoped.Objects != 0 || result.Scoped.Bytes != 0 || result.Total.Objects != 0 || len(result.Children) != 0 {
		t.Errorf("counted %d files of %d bytes, %d in all, %d children below the mount; want none", result.Scoped.Objects, result.Scoped.Bytes, result.Total.Objects, len(result.Children))
	}
}
