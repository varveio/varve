// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// inventoryInUse is the record with one inventory in use for one storage.
// No reader of an inventory can be built in this package, so the handle is
// given here and the listing it names is held in memory (memoryInventory).
type inventoryInUse struct {
	*sqlite.Store
	id     extid.StorageID
	handle storage.InventoryHandleRecord
}

func (record inventoryInUse) GetInventoryHandle(ctx context.Context, id extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	if id == record.id {
		return record.handle, true, nil
	}
	return record.Store.GetInventoryHandle(ctx, id)
}

// StoredFigures is the record's, read in the snapshot of record.handle,
// which no stored totals are counted for.
func (record inventoryInUse) StoredFigures(ctx context.Context, id extid.StorageID, path string, every bool) (storage.StoredFigures, error) {
	figures, err := record.Store.StoredFigures(ctx, id, path, every)
	if err == nil && id == record.id {
		figures.InventoryID, figures.ManifestSHA256 = record.handle.InventoryID, record.handle.ManifestSHA256
	}
	return figures, err
}

// memoryPrefixes is a Bucket inventory's listing of one level, held in
// memory, served in pages of two. Like the inventory's reader it says it
// observed the level at the inventory's publication. It refuses a read
// given a live budget (liveBudget).
type memoryPrefixes struct {
	children []storage.BucketChild
	at       time.Time
}

func (listing memoryPrefixes) ListBucketChildren(ctx context.Context, _ storage.BucketRecord, request storage.BucketChildrenRequest) (storage.BucketChildrenResult, error) {
	if request.Live {
		return storage.BucketChildrenResult{}, errors.New("not read live")
	}
	if liveBudget(ctx) {
		return storage.BucketChildrenResult{}, errors.New("an inventory's read was given the live budget")
	}
	start := 0
	if request.Cursor != nil {
		start = int((*request.Cursor)[0] - '0')
	}
	end := min(start+2, len(listing.children))
	result := storage.BucketChildrenResult{Items: listing.children[start:end], ObservedAt: listing.at, Source: storage.EntrySourceInventory}
	if end < len(listing.children) {
		next := string(rune('0' + end))
		result.NextCursor = &next
	}

	return result, nil
}

// TestListEntriesOfABucketFromItsInventory lists a Bucket prefix from the
// inventory in use, read in several pages: lengths and no space on disk, a
// key that is an object and a prefix as one entry (the reader's navigable
// object row), a key that is not UTF-8, and the inventory named in the
// listing with the end of its listing, not its publication. The live budget
// does not bound the read. A page in name order reads that page alone, so
// the first page of two has no total. A cursor is good only while that
// inventory is in use.
func TestListEntriesOfABucketFromItsInventory(t *testing.T) {
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region})
	inventory := extid.Payload{4, 5, 6}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 192735911, time.UTC)
	published := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	repository := &inventoryInUse{Store: record.store, id: bucket, handle: storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: published, ListingFinishedAt: &finished}}
	size, files, subtreeSize := int64(1024), int64(310), int64(8246337208)
	stats := &storage.ListingStats{Count: files, Bytes: &subtreeSize}
	listing := memoryPrefixes{at: published, children: []storage.BucketChild{
		{Path: "atlas/2026/", Type: storage.EntryKindPrefix, Navigable: true, ListingStats: stats},
		{Path: "atlas/drafts/", Type: storage.EntryKindObject, Navigable: true, ExactBytes: &size, ListingStats: stats},
		{Path: "atlas/notes.txt", Type: storage.EntryKindObject, ExactBytes: &size},
		{Path: "atlas/\xff", Type: storage.EntryKindObject, ExactBytes: &size},
	}}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Buckets: listing}, nil, nil)
	client := localClient(t, Backend{Service: service, Store: record.backend.Store})

	path, limit, budget := "atlas/", 2, 1
	response, err := client.ListEntriesWithResponse(t.Context(), "archive", &apiv1.ListEntriesParams{Path: &path, Limit: &limit, MaxDurationSeconds: &budget})
	if err != nil {
		t.Fatal(err)
	}
	page := response.JSON200
	if page == nil || !slices.Equal(entryNames(page), []string{"2026/", "drafts/"}) || page.Total != nil || page.NextCursor == nil {
		t.Fatalf("first page = %s", response.Body)
	}
	if page.Listing.Source != apiv1.SourceInventory || page.Listing.InventoryID == nil || *page.Listing.InventoryID != (extid.ID{Type: extid.Inventory, Payload: inventory}).String() {
		t.Fatalf("listing = %s", response.Body)
	}
	if !page.Listing.ObservedAt.Equal(finished) || page.Listing.Coverage != apiv1.CoverageFull {
		t.Fatalf("listing = %+v, want observed at %s, the end of the listing", page.Listing, finished)
	}
	if prefix := page.Items[0]; prefix.Kind != apiv1.EntryKindPrefix || prefix.Entry != nil || prefix.Subtree == nil || prefix.Subtree.SizeBytes == nil || *prefix.Subtree.SizeBytes != subtreeSize || prefix.Subtree.AllocatedBytes != nil {
		t.Fatalf("prefix = %s", response.Body)
	}
	if both := page.Items[1]; both.Kind != apiv1.EntryKindObjectAndPrefix || both.Entry == nil || both.Entry.SizeBytes == nil || *both.Entry.SizeBytes != size || both.Subtree == nil || both.Subtree.SizeBytes == nil || *both.Subtree.SizeBytes != subtreeSize {
		t.Fatalf("object and prefix = %s", response.Body)
	}

	cursor := page.NextCursor
	next, err := client.ListEntriesWithResponse(t.Context(), "archive", &apiv1.ListEntriesParams{Path: &path, Limit: &limit, MaxDurationSeconds: &budget, Cursor: cursor})
	if err != nil || next.JSON200 == nil || !slices.Equal(entryNames(next.JSON200), []string{"notes.txt", "\uFFFD"}) || next.JSON200.NextCursor != nil {
		t.Fatalf("second page = %v %s", err, next.Body)
	}
	if object := next.JSON200.Items[0]; object.Kind != apiv1.EntryKindObject || object.Entry == nil || object.Entry.AllocatedBytes != nil || object.Subtree != nil {
		t.Fatalf("object = %s", next.Body)
	}
	if odd := next.JSON200.Items[1]; odd.Path != nil || odd.RawKey == nil || string(*odd.RawKey) != "atlas/\xff" {
		t.Fatalf("key that is not UTF-8 = %s", next.Body)
	}

	replaced := extid.Payload{7, 8, 9}
	repository.handle.InventoryID = &replaced
	_, err = client.ListEntriesWithResponse(t.Context(), "archive", &apiv1.ListEntriesParams{Path: &path, Limit: &limit, MaxDurationSeconds: &budget, Cursor: cursor})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
}

// memoryFolders is a Filesystem inventory's listing, held in memory by
// folder, read in one page. Like the inventory's reader it says it observed
// the folder at the inventory's publication, and it counts the entries the
// whole listing could not read. It refuses a read given a live budget
// (liveBudget).
type memoryFolders struct {
	folders map[string][]storage.FilesystemEntry
	unread  int64
}

func (memoryFolders) ListBucketChildren(context.Context, storage.BucketRecord, storage.BucketChildrenRequest) (storage.BucketChildrenResult, error) {
	return storage.BucketChildrenResult{}, errors.New("no Bucket")
}

func (listing memoryFolders) ListFilesystemInventoryChildren(ctx context.Context, _ storage.FilesystemRecord, handle storage.InventoryHandleRecord, request storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error) {
	if liveBudget(ctx) {
		return storage.FilesystemContentsResult{}, errors.New("an inventory's read was given the live budget")
	}
	entries, ok := listing.folders[request.Scope]
	if !ok {
		return storage.FilesystemContentsResult{}, apierr.New(apierr.CodeInvalidPath, "no such folder", nil)
	}

	return storage.FilesystemContentsResult{Items: entries, ObservedAt: handle.PublishedAt, UnreadEntries: listing.unread}, nil
}

// TestListEntriesOfAFilesystemFromItsInventory lists a Filesystem folder
// from the inventory in use. It preserves allocation and file counts when
// lengths are unknown, and reports unread entries and unknown lengths together.
func TestListEntriesOfAFilesystemFromItsInventory(t *testing.T) {
	record := newTestRecord(t)
	inventory := extid.Payload{4, 5, 6}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 192735911, time.UTC)
	published := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	repository := inventoryInUse{Store: record.store, id: record.id, handle: storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: published, ListingFinishedAt: &finished}}
	length, blocks := int64(19), int64(4096)
	listing := memoryFolders{unread: 2, folders: map[string][]storage.FilesystemEntry{
		"atlas": {
			{Key: []byte("atlas/README.md"), Kind: "file", Length: &length, Size: &blocks},
			{Key: []byte("atlas/runs/"), Kind: "dir", Size: &blocks, Stats: &storage.ListingStats{Count: 1, Bytes: &blocks}},
		},
		"atlas/runs": {
			{Key: []byte("atlas/runs/42"), Kind: "file", Size: &blocks},
		},
	}}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Buckets: listing}, nil, nil)
	client := localClient(t, Backend{Service: service, Store: record.backend.Store})

	path, budget := "atlas", 1
	response, err := client.ListEntriesWithResponse(t.Context(), "work", &apiv1.ListEntriesParams{Path: &path, MaxDurationSeconds: &budget})
	if err != nil {
		t.Fatal(err)
	}
	page := response.JSON200
	if page == nil || !slices.Equal(entryNames(page), []string{"README.md", "runs"}) || page.Total == nil || *page.Total != 2 {
		t.Fatalf("entries = %s", response.Body)
	}
	wantWarnings := []apiv1.EntryWarning{
		{Code: apiv1.EntryWarningCodeUnreadEntries, Count: 2},
		{Code: apiv1.EntryWarningCodeUnknownLengths, Count: 1},
	}
	if page.Listing.Coverage != apiv1.CoverageTruncated || !slices.Equal(page.Warnings, wantWarnings) {
		t.Fatalf("coverage and warnings = %s", response.Body)
	}
	if !page.Listing.ObservedAt.Equal(finished) {
		t.Fatalf("observed at %s, want %s, the end of the listing", page.Listing.ObservedAt, finished)
	}
	if file := page.Items[0]; file.Entry == nil || file.Entry.SizeBytes == nil || *file.Entry.SizeBytes != length || file.Entry.AllocatedBytes == nil || *file.Entry.AllocatedBytes != blocks {
		t.Fatalf("file = %s", response.Body)
	}
	folder := page.Items[1]
	if folder.Kind != apiv1.EntryKindDirectory || folder.Entry != nil || folder.Subtree == nil ||
		folder.Subtree.FileCount != 1 || folder.Subtree.SizeBytes != nil ||
		folder.Subtree.AllocatedBytes == nil || *folder.Subtree.AllocatedBytes != blocks {
		t.Fatalf("folder = %s", response.Body)
	}

	below := "atlas/runs"
	response, err = client.ListEntriesWithResponse(t.Context(), "work", &apiv1.ListEntriesParams{Path: &below})
	if err != nil {
		t.Fatal(err)
	}
	page = response.JSON200
	if page == nil || !slices.Equal(entryNames(page), []string{"42"}) || !slices.Equal(page.Warnings, wantWarnings) {
		t.Fatalf("entries and warnings = %s", response.Body)
	}
	if file := page.Items[0]; file.Entry == nil || file.Entry.SizeBytes != nil ||
		file.Entry.AllocatedBytes == nil || *file.Entry.AllocatedBytes != blocks {
		t.Fatalf("file = %s", response.Body)
	}
}

// TestListEntriesCarryAnUnwritableTimeAsUnknown lists a Filesystem file and
// a Bucket object whose listed time is in the year 10000, which no
// timestamp the API writes can hold. The listing still answers, with the
// entry and its time unknown.
func TestListEntriesCarryAnUnwritableTimeAsUnknown(t *testing.T) {
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region})
	inventory := extid.Payload{4, 5, 6}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 0, time.UTC)
	published := time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)
	handle := storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: published, ListingFinishedAt: &finished}
	modified := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	size := int64(1)

	files := memoryFolders{folders: map[string][]storage.FilesystemEntry{
		"atlas": {{Key: []byte("atlas/f"), Kind: "file", Length: &size, Size: &size, LastModified: &modified}},
	}}
	objects := memoryPrefixes{at: published, children: []storage.BucketChild{
		{Path: "atlas/o", Type: storage.EntryKindObject, ExactBytes: &size, ExactModifiedAt: &modified},
	}}
	for _, test := range []struct {
		name     string
		storage  string
		path     string
		service  *storage.Service
		wantName string
	}{
		{"Filesystem file", "work", "atlas", teststorage.New(inventoryInUse{Store: record.store, id: record.id, handle: handle}, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Buckets: files}, nil, nil), "f"},
		{"Bucket object", "archive", "atlas/", teststorage.New(inventoryInUse{Store: record.store, id: bucket, handle: handle}, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Buckets: objects}, nil, nil), "o"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := localClient(t, Backend{Service: test.service, Store: record.backend.Store})

			response, err := client.ListEntriesWithResponse(t.Context(), test.storage, &apiv1.ListEntriesParams{Path: &test.path})
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode() != http.StatusOK || response.JSON200 == nil || !slices.Equal(entryNames(response.JSON200), []string{test.wantName}) {
				t.Fatalf("entries = %d %s, want the one entry", response.StatusCode(), response.Body)
			}

			var page struct {
				Items []struct {
					Entry map[string]json.RawMessage `json:"entry"`
				} `json:"items"`
			}
			if err := json.Unmarshal(response.Body, &page); err != nil {
				t.Fatal(err)
			}
			if at, present := page.Items[0].Entry["last_modified_at"]; !present || string(at) != "null" {
				t.Fatalf("entry = %s, want last_modified_at null", response.Body)
			}
		})
	}
}

// liveBudget reports whether ctx ends as soon as the tests' live budget,
// a few seconds, would end it: the time limit a read-only server sets every
// read of an inventory (InventoryReadLimit) is longer.
func liveBudget(ctx context.Context) bool {
	deadline, bounded := ctx.Deadline()
	return bounded && time.Until(deadline) < time.Minute
}
