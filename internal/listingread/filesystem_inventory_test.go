// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"reflect"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/storage"
)

// TestExcludesBelowMatchesDirectoryBoundary matches an exclusion under a
// level on a directory boundary: "dir/nested2/" is not under "dir/nested/".
func TestExcludesBelowMatchesDirectoryBoundary(t *testing.T) {
	metadata := reader.Metadata{Coverage: &reader.Coverage{Exclusions: []string{"dir/nested2/inventories/"}}}
	for _, test := range []struct {
		scope string
		below bool
	}{
		{"", true},
		{"dir/", true},
		{"dir/nested2/", true},
		{"dir/nested/", false},
		{"empty/", false},
	} {
		if below := excludesBelow(metadata, []byte(test.scope)); below != test.below {
			t.Errorf("scope %q: excluded below = %t, want %t", test.scope, below, test.below)
		}
	}
}

// TestExcludedMountComparesDevices decides from the directory's and its
// parent's devices, or the root's for a directory directly in the root:
// the same device lists in full; another device, or an unknown one, may be
// a mount the listing skipped.
func TestExcludedMountComparesDevices(t *testing.T) {
	one, two := uint64(1), uint64(2)
	for _, test := range []struct {
		name      string
		directory *uint64
		parent    *uint64
		same      bool
	}{
		{"same device", &one, &one, true},
		{"another device", &two, &one, false},
		{"unknown device", nil, &one, false},
	} {
		if same := sameDevice(test.directory, test.parent); same != test.same {
			t.Errorf("%s: same = %t", test.name, same)
		}
	}
	for _, test := range []struct {
		name  string
		root  *uint64
		issue *storage.EntryIssue
	}{
		{"root's device", &one, nil},
		{"another device than the root's", &two, new(storage.EntryIssueNestedMount)},
		{"unknown root device", nil, new(storage.EntryIssueError)},
	} {
		root := func(context.Context) (*uint64, error) { return test.root, nil }
		issue, err := listedDirectoryIssue(context.Background(), nil, listing.Entry{Key: []byte("empty/"), Device: &one}, root)
		if err != nil || !reflect.DeepEqual(issue, test.issue) {
			t.Errorf("directory in the root, %s: issue = %v, %v", test.name, issue, err)
		}
	}
	for scope, parent := range map[string]string{"a/": "", "a/b/": "a/", "a/b/c/": "a/b/"} {
		if got := string(parentDirectoryKey([]byte(scope))); got != parent {
			t.Errorf("parent of %q = %q, want %q", scope, got, parent)
		}
	}
}
