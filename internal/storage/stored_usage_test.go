// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/usage"
)

// The record's count of a path: a child folder the nearest registered
// path's profile names has its own count, also in a capped list; a folder
// it does not name is bounded by what the list leaves unnamed, or one
// object when that is a folder holding only its own key; an exact key
// holds one object at most; and a path with no profile above it has the
// inventory's count, the root's own.
func TestStoredFiguresCountAPathByTheProfileAbove(t *testing.T) {
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	named := func(name string, files int64) usage.ProfileChild {
		return usage.ProfileChild{Name: name, ProfileMeasure: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: files}}}
	}
	inventory := int64(5_000_000)
	root := usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 5_000_000}}}
	root.Direct.Files = 1_500_000
	root.Children = usage.ProfileChildren{Top: []usage.ProfileChild{named("small/", 500), named("big/", 3_000_000)}, Other: usage.ProfileCount{Files: 0}, Folders: 2, Capped: true}
	figures := StoredFigures{Profiles: map[string]usage.Profile{"": root}, InventoryFiles: &inventory}

	for _, test := range []struct {
		path  string
		files int64
		exact bool
	}{
		{"", 5_000_000, true},
		{"small/", 500, true},
		{"small/deeper/", 500, false},
		{"big/", 3_000_000, true},
		{"tiny/", 1, false},
		{"file.txt", 1, false},
	} {
		files, exact := figures.files(bucket, test.path)
		if files == nil || *files != test.files || exact != test.exact {
			t.Errorf("%q: %v, %t; want %d, %t", test.path, files, exact, test.files, test.exact)
		}
	}

	if files, exact := (StoredFigures{InventoryFiles: &inventory}).files(bucket, "a/"); files == nil || *files != inventory || exact {
		t.Errorf("no profile: %v, %t; want the inventory's count, not the path's own", files, exact)
	}
}
