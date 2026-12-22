// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// TestListEntriesSortsByRegistrationAndTags lists a folder live, one
// entry a page, by registration time and by effective tags: sort/b is the
// only entry registered and sets owner ana, and the others inherit owner
// zoe from sort. Each entry's registration and tags are joined before the
// sort, so the order holds across every page.
func TestListEntriesSortsByRegistrationAndTags(t *testing.T) {
	ctx := context.Background()
	markers := localfs.MarkerDisk{Locate: func(ctx context.Context, _ *os.File, directory string) (mounts.Location, error) {
		return everyFolderIsATop(ctx, directory)
	}}
	service := testServiceWith(t, storage.Machine{Locate: everyFolderIsATop, Markers: markers}, storage.Readers{})
	root := t.TempDir()
	for name, contents := range map[string]string{"sort/a": "abc", "sort/b": "abcd", "sort/c": "abcde", "sort/d/inside": "directory"} {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: root})
	if err != nil {
		t.Fatal(err)
	}
	id := added.Resource.ID()
	store := storeOf(t, service)
	registered := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	for path, owner := range map[string]string{"sort": "zoe", "sort/b": "ana"} {
		if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: path, Input: storage.RegisterPathInput{Tags: map[string]string{"owner": owner}}}}, registered); err != nil {
			t.Fatal(err)
		}
	}

	live := storage.EntrySourceLive
	for _, test := range []struct {
		sort storage.EntrySort
		want string
	}{
		{storage.EntrySortRegistered, "b,a,c,d"},
		{storage.EntrySortTags, "a,c,d,b"},
	} {
		request := storage.EntriesRequest{Source: &live, Sort: test.sort, Descending: true, Limit: 1}
		var names []string
		for range 4 {
			page, err := service.ListEntries(ctx, id, "sort", request)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Items) != 1 || page.Total == nil || *page.Total != 4 {
				t.Fatalf("%s: page = %+v, want one entry of four", test.sort, page)
			}
			names = append(names, string(page.Items[0].Name))
			request.Cursor = page.NextCursor
		}
		if got := strings.Join(names, ","); got != test.want || request.Cursor != nil {
			t.Errorf("%s descending: pages %s, next %v; want %s and no next page", test.sort, got, request.Cursor, test.want)
		}
	}
}
