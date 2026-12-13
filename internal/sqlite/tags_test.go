// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// ListUsageRegistrations reads the paths whose bytes begin with the prefix,
// each with its description and direct tags: neither the path the prefix
// names without its "/", nor a sibling that sorts right after it, nor
// another's tags; an empty prefix reads every path.
func TestListUsageRegistrationsReadsThePathsUnderAPrefix(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, path := range []string{"", "a", "a/b", "a/b/c", "a0", "ab", "b"} {
		if _, err := store.PatchTags(ctx, id.Owner(), path, map[string]string{"path": path + "!", "kind": "test"}, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.SetDescription(ctx, id.Owner(), "a/b", "described", now); err != nil {
		t.Fatal(err)
	}

	for prefix, want := range map[string][]string{
		"a/": {"a/b", "a/b/c"},
		"a":  {"a", "a/b", "a/b/c", "a0", "ab"},
		"c":  {},
		"":   {"", "a", "a/b", "a/b/c", "a0", "ab", "b"},
	} {
		got, err := store.ListUsageRegistrations(ctx, id, prefix)
		if err != nil {
			t.Fatal(err)
		}
		paths := []string{}
		for _, registration := range got {
			paths = append(paths, registration.Path)
			tags := map[string]string{"path": registration.Path + "!", "kind": "test"}
			description := ""
			if registration.Path == "a/b" {
				description = "described"
			}
			if !reflect.DeepEqual(registration.Tags, tags) || registration.Description != description {
				t.Fatalf("prefix %q: %+v, want tags %v and description %q", prefix, registration, tags, description)
			}
		}
		if !reflect.DeepEqual(paths, want) {
			t.Fatalf("prefix %q: paths %q, want %q", prefix, paths, want)
		}
	}
}

func TestListTagsForPathsBatchesDeduplicatedPathsInOrder(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	ctx := context.Background()
	now := time.Now().UTC()
	paths := make([]string, 0, 80000)
	for index := 39999; index >= 0; index-- {
		path := fmt.Sprintf("path-%05d", index)
		paths = append(paths, path, path)
	}
	want := make([]storage.TagRecord, 0)
	for _, index := range []int{0, 198, 199, 200, 201, 39999} {
		path := fmt.Sprintf("path-%05d", index)
		if _, err := store.PatchTags(ctx, id.Owner(), path, map[string]string{"b": "second", "a": "first"}, now); err != nil {
			t.Fatal(err)
		}
		want = append(want, storage.TagRecord{Path: path, Key: "a", Value: "first"}, storage.TagRecord{Path: path, Key: "b", Value: "second"})
	}

	got, err := store.ListTagsForPaths(ctx, id.Owner(), paths)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tags = %#v, want %#v", got, want)
	}
	if paths[0] != "path-39999" || len(paths) != 80000 {
		t.Fatal("tag read changed caller paths")
	}

	empty, err := store.ListTagsForPaths(ctx, id.Owner(), nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty tag read = (%v, %v)", empty, err)
	}
}
