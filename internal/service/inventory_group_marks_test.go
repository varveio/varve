// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// A group read from an inventory that left something out carries the
// truncation mark the usage report of the same path carries, though every
// entry the listing holds was read.
func TestQueryGroupsFromATruncatedInventoryAreTruncated(t *testing.T) {
	record := newWiredRecord(t)
	bucket := record.addGCSBucket(t, "fixture-gcs")
	typed, err := extid.Parse(bucket)
	if err != nil {
		t.Fatal(err)
	}
	id := extid.StorageID{ID: typed}
	status, body := record.call(t, "POST", "/api/v1/storage/"+bucket+"/paths", `{"path":"","tags":{"team":"keep"},"refresh":false}`)
	if status != 201 && status != 200 {
		t.Fatalf("registerPath = %d %v", status, body)
	}

	excluded := gcsListing(t)
	editManifest(t, excluded, func(manifest map[string]any) {
		swathExtension(manifest)["coverage"].(map[string]any)["exclusions"] = []any{"*.tmp"}
	})
	seedGroupInventory(t, record.backend, id, excluded)

	status, body = record.call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups"],"group_by":["team"],"filter":{"storage_ids":[%q]}}`, bucket))
	if status != 200 {
		t.Fatalf("query = %d %v", status, body)
	}
	group := body["groups"].(map[string]any)["team"].(map[string]any)
	values := group["values"].([]any)
	if group["basis"] != "partition" || len(values) != 1 {
		t.Fatalf("group = %v", group)
	}
	value := values[0].(map[string]any)
	if value["file_count"] == nil || value["truncated_count"] != float64(1) {
		t.Fatalf("value = %v, want truncated_count 1", value)
	}
}

// An undated file a registration counts makes its newest time unknown,
// whichever order the walk hands the files over in.
func TestGroupNewestIsUnknownWithAnUndatedFile(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	selection := storage.GroupInventory{Paths: []string{""}, Matches: []string{""}}
	dated := measuredEntry("a", 4096, nil, 1, 1, false)
	undated := measuredEntry("b", 4096, nil, 1, 2, true)

	for name, entries := range map[string][]listing.Entry{
		"undated last":  {undated, dated},
		"undated first": {dated, undated},
	} {
		own, err := groupListing(t.Context(), id, selection, reversedInventory{entries: entries}, nil, "", nil, 0, false, false, maxLinkedFiles)
		if err != nil {
			t.Fatal(err)
		}
		figure := own[""]
		if figure.Files != 2 || figure.Modified != nil {
			t.Errorf("%s: files %d, newest %v, want 2 files and no newest time", name, figure.Files, figure.Modified)
		}
	}
}

// A registration is listed when the listing has its path or anything below
// it, though a registration below owns every file there; one the listing
// has nothing of is not.
func TestGroupListedPaths(t *testing.T) {
	device := uint64(7)
	cases := []struct {
		name     string
		id       extid.StorageID
		matches  []string
		entries  []listing.Entry
		listed   []string
		unlisted []string
	}{{
		name:    "filesystem",
		id:      extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}},
		matches: []string{"empty", "proj", "proj/run", "gone"},
		entries: []listing.Entry{
			measuredEntry("empty/", 512, &device, 1, 1, false),
			measuredEntry("proj/", 512, &device, 1, 2, false),
			measuredEntry("proj/run/", 512, &device, 1, 3, false),
			measuredEntry("proj/run/a", 4096, &device, 1, 4, false),
		},
		listed:   []string{"empty", "proj", "proj/run"},
		unlisted: []string{"gone"},
	}, {
		name:    "bucket",
		id:      extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}},
		matches: []string{"logs/", "logs/2026/", "gone/"},
		entries: []listing.Entry{
			{Key: []byte("logs/2026/a"), Kind: listing.KindObject, Size: new(int64)},
		},
		listed:   []string{"logs/", "logs/2026/"},
		unlisted: []string{"gone/"},
	}}
	for _, test := range cases {
		selection := storage.GroupInventory{Paths: test.matches, Matches: test.matches}
		own, err := groupListing(t.Context(), test.id, selection, reversedInventory{entries: test.entries}, nil, "", nil, 0, false, false, maxLinkedFiles)
		if err != nil {
			t.Fatal(err)
		}

		for _, path := range test.listed {
			if !own[path].Listed {
				t.Errorf("%s: %q is not listed, want listed", test.name, path)
			}
		}
		for _, path := range test.unlisted {
			if own[path].Listed {
				t.Errorf("%s: %q is listed, want not listed", test.name, path)
			}
		}
		if parent := test.listed[0]; own[parent].Files != 0 {
			t.Errorf("%s: %q owns %d files, want 0", test.name, parent, own[parent].Files)
		}
	}
}

// A group counts no entry the listing cannot identify, as the usage report
// of the same path does: two names of one symbolic link without a link
// count, and an entry of kind unknown, add no space on disk, and leave the
// figure a lower bound. A listing of names alone, which records no link
// count for anything, still counts its entries.
func TestGroupLeavesOutWhatTheListingCannotIdentify(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	selection := storage.GroupInventory{Paths: []string{"data"}, Matches: []string{"data"}}
	device := uint64(7)
	symlink := func(key string) listing.Entry {
		return listing.Entry{Key: []byte(key), Kind: listing.KindSymlink, AllocatedBytes: new(int64(4096)), Device: &device, Inode: new(uint64(9))}
	}
	entries := []listing.Entry{
		measuredEntry("data/", 0, &device, 1, 1, false),
		measuredEntry("data/a", 4096, &device, 1, 2, false),
		symlink("data/link"),
		symlink("data/link-again"),
		{Key: []byte("data/odd"), Kind: listing.KindUnknown, AllocatedBytes: new(int64(4096))},
	}

	own, err := groupListing(t.Context(), id, selection, reversedInventory{entries: entries}, nil, "", nil, 0, false, false, maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	figure := own["data"]
	if figure.Files != 1 || figure.AllocatedBytes == nil || *figure.AllocatedBytes != 4096 || figure.KnownAllocatedBytes != 4096 || !figure.Truncated {
		t.Fatalf("figure = %+v (%v bytes on disk), want data/a alone, 4096 bytes on disk, truncated", figure, deref(figure.AllocatedBytes))
	}

	names, err := groupListing(t.Context(), id, selection, reversedInventory{entries: entries[:3]}, nil, "", nil, 0, false, true, maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	if names["data"].Files != 1 || names["data"].Truncated {
		t.Fatalf("names-only figure = %+v, want data/a counted and no mark", names["data"])
	}
}
