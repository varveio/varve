// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestPrefixUnder reads what the paths under a path begin with. A Bucket's
// key holds no path, though AtOrUnder reads run as naming the prefix run/.
func TestPrefixUnder(t *testing.T) {
	for _, test := range []struct {
		name string
		kind extid.Type
		path string
		want *string
	}{
		{"FilesystemRoot", extid.Filesystem, "", new("")},
		{"FilesystemFolder", extid.Filesystem, "atlas/runs", new("atlas/runs/")},
		{"BucketRoot", extid.Bucket, "", new("")},
		{"BucketPrefix", extid.Bucket, "atlas/runs/", new("atlas/runs/")},
		{"BucketPrefixWithAnEmptyName", extid.Bucket, "atlas//", new("atlas//")},
		{"BucketKey", extid.Bucket, "atlas/runs", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := storage.PrefixUnder(test.kind, test.path)
			if (got == nil) != (test.want == nil) || got != nil && *got != *test.want {
				t.Errorf("PrefixUnder(%q) = %v, want %v", test.path, deref(got), deref(test.want))
			}
		})
	}
}

// deref is the text a message shows, nil for none.
func deref(text *string) any {
	if text == nil {
		return nil
	}
	return *text
}
