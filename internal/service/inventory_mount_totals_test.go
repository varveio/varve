// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

func TestFreshFilesystemInventoryMountCount(t *testing.T) {
	record := openV1Record(t)
	id, root := record.InventoryFilesystemID(t)
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The listing has no root row. A directory containing a listed child
	// supplies the root's device, so the empty directory can be classified.
	data := filepath.Join(root, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "file"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	listInUse(t, record, id)

	for _, test := range []struct {
		name  string
		path  string
		items int
	}{
		{name: "nonempty", items: 2},
		{name: "empty", path: "empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := record.Client.ListEntriesWithResponse(t.Context(), id.String(), &apiv1.ListEntriesParams{
				Source: new(apiv1.SourceInventory), Path: &test.path,
			})
			if err != nil {
				t.Fatal(err)
			}
			got := response.JSON200
			if got == nil || got.Listing.Coverage != apiv1.CoverageFull || len(got.Items) != test.items {
				t.Fatalf("entries = %s, want full inventory coverage with %d rows", response.Body, test.items)
			}
			if count := got.Listing.NestedMountCount; count == nil || *count != 0 {
				t.Errorf("entries = %s, want nested_mount_count: 0", response.Body)
			}
		})
	}
}

type unclassifiableFilesystemChildren struct{}

func (unclassifiableFilesystemChildren) ListFilesystemChildren(context.Context, *os.File, storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error) {
	return storage.FilesystemContentsResult{Items: []storage.FilesystemEntry{
		{Key: []byte("unknown/"), Kind: listing.KindDir.String(), Issue: new(storage.EntryIssueError)},
	}}, nil
}

func TestLiveFilesystemEntriesMountCount(t *testing.T) {
	record := openV1Record(t)
	created, err := record.AddStorage(t.Context(), apiv1.CreateStorageRequest{
		Kind:        apiv1.StorageKindFilesystem,
		Settings:    swathtest.NewStorageSettings(apiv1.NewFilesystem{Path: t.TempDir()}),
		LiveListing: new(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Storage.ID
	params := &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive)}

	t.Run("empty", func(t *testing.T) {
		response, err := record.Client.ListEntriesWithResponse(t.Context(), id, params)
		if err != nil {
			t.Fatal(err)
		}
		got := response.JSON200
		if got == nil || got.Listing.Coverage != apiv1.CoverageFull || len(got.Items) != 0 {
			t.Fatalf("entries = %s, want a complete empty live listing", response.Body)
		}
		if count := got.Listing.NestedMountCount; count == nil || *count != 0 {
			t.Errorf("entries = %s, want nested_mount_count: 0", response.Body)
		}
	})
	t.Run("unclassifiable", func(t *testing.T) {
		backend := record.backend
		backend.Explore = teststorage.NewExplore(record.store, explore.Readers{
			Children: unclassifiableFilesystemChildren{},
			Roots:    localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()},
		}, nil)
		live := v1Over(t, backend, record.home)
		response, err := live.Client.ListEntriesWithResponse(t.Context(), id, params)
		if err != nil {
			t.Fatal(err)
		}
		got := response.JSON200
		if got == nil || len(got.Items) != 1 || got.Items[0].Issue == nil || *got.Items[0].Issue != apiv1.EntryIssueEntryError {
			t.Fatalf("entries = %s, want a live listing with an unclassifiable directory", response.Body)
		}
		if got.Listing.NestedMountCount != nil {
			t.Errorf("entries = %s, want nested_mount_count omitted", response.Body)
		}
	})
}
