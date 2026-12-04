// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestAncestorsAreResourceAwareAndEndAtRoot(t *testing.T) {
	tests := []struct {
		name         string
		resourceType extid.Type
		path         string
		want         []string
	}{
		{name: "filesystem", resourceType: extid.Filesystem, path: "runs/42/x", want: []string{"runs/42/x", "runs/42", "runs", ""}},
		{name: "filesystem single component", resourceType: extid.Filesystem, path: "runs", want: []string{"runs", ""}},
		{name: "filesystem root", resourceType: extid.Filesystem, path: "", want: []string{""}},
		{name: "bucket", resourceType: extid.Bucket, path: "a/b/c", want: []string{"a/b/c", "a/b/", "a/", ""}},
		{name: "bucket empty components", resourceType: extid.Bucket, path: "/a/b", want: []string{"/a/b", "/a/", "/", ""}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			iterator := storage.AncestorsFor(test.resourceType, test.path)
			var got []string
			for path, ok := iterator.Next(); ok; path, ok = iterator.Next() {
				got = append(got, path)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("ancestors(%q) = %q, want %q", test.path, got, test.want)
			}
		})
	}
}
