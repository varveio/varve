// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"slices"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

func TestNearestAbove(t *testing.T) {
	for _, test := range []struct {
		kind extid.Type
		path string
		in   []string
		want string
		ok   bool
	}{
		{extid.Bucket, "a/b/c", []string{"", "a/", "a/b/c"}, "a/", true},
		{extid.Bucket, "a/b/", []string{"", "a/b/"}, "", true},
		{extid.Bucket, "a/b/", []string{"a"}, "", false},
		{extid.Filesystem, "a/b/c", []string{"a", "a/b/c"}, "a", true},
		{extid.Filesystem, "", []string{""}, "", false},
	} {
		got, ok := NearestAbove(test.kind, test.path, func(above string) bool { return slices.Contains(test.in, above) })
		if got != test.want || ok != test.ok {
			t.Errorf("above %q in %q: %q, %t; want %q, %t", test.path, test.in, got, ok, test.want, test.ok)
		}
	}
}

func TestOwnObjectBelow(t *testing.T) {
	owns := map[string]int64{"a": 1, "a/": 1, "a/b/": 0, "b/": 0, "b/c": 2}
	paths := []string{"a", "a/", "a/b/", "b/", "b/c"}
	for path, want := range map[string]bool{"": true, "a": false, "a/": false, "a/b/": false, "b/": true, "c/": false} {
		if got := OwnObjectBelow(paths, path, func(below string) int64 { return owns[below] }); got != want {
			t.Errorf("below %q: %t", path, got)
		}
	}
}

func TestSubtreesHold(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	subtrees := []storagepath.Subtree{{Path: "a", Excluding: []string{"a/b"}}, {Path: "c"}}
	for path, want := range map[string]bool{"": false, "a": true, "ab": false, "a/b": false, "a/b/c": false, "a/bc": true, "c/d": true} {
		if got := SubtreesHold(id, subtrees, path); got != want {
			t.Errorf("%q held: %t", path, got)
		}
	}
}
