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
