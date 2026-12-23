// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
)

// scopeOnlyLister is a listing of the one folder scope, which fails every
// question outside it as an error, as a reader that holds nothing above
// its scope may.
type scopeOnlyLister struct {
	scope   []byte
	entries []listing.Entry
}

func (lister scopeOnlyLister) within(key []byte) error {
	if bytes.HasPrefix(key, lister.scope) || bytes.Equal(append(bytes.Clone(key), '/'), lister.scope) {
		return nil
	}
	return fmt.Errorf("%q: %w", key, errAboveScope)
}

func (lister scopeOnlyLister) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	if err := lister.within(request.Prefix); err != nil {
		return listing.Page{}, err
	}

	var page listing.Page
	for _, entry := range lister.entries {
		rest, ok := bytes.CutPrefix(entry.Key, request.Prefix)
		if !ok || len(rest) == 0 || bytes.Contains(bytes.TrimSuffix(rest, []byte("/")), []byte("/")) {
			continue
		}
		page.Entries = append(page.Entries, entry)
	}
	return page, nil
}

func (lister scopeOnlyLister) Lookup(_ context.Context, key []byte) (listing.LookupResult, error) {
	if err := lister.within(key); err != nil {
		return listing.LookupResult{}, err
	}

	for _, entry := range lister.entries {
		if bytes.Equal(entry.Key, key) || entry.Kind == listing.KindDir && bytes.Equal(entry.Key, append(bytes.Clone(key), '/')) {
			return listing.LookupResult{State: listing.LookupPresent, Entry: &entry}, nil
		}
	}
	return listing.LookupResult{State: listing.LookupAbsent}, nil
}

func (lister scopeOnlyLister) Walk(_ context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	if err := lister.within(request.Prefix); err != nil {
		return listing.WalkSummary{}, err
	}

	var batch listing.WalkBatch
	for _, entry := range lister.entries {
		if bytes.HasPrefix(entry.Key, request.Prefix) {
			batch.Entries = append(batch.Entries, entry)
		}
	}
	return listing.WalkSummary{Entries: int64(len(batch.Entries))}, emit(batch)
}

func (scopeOnlyLister) Close() error {
	return nil
}

// scopedEntry is a row of the listing on device 7.
func scopedEntry(key string, kind listing.Kind, inode uint64) listing.Entry {
	device, links, size, allocated := uint64(7), uint32(1), int64(6), int64(4096)
	entry := listing.Entry{Key: []byte(key), Kind: kind, Device: &device, Inode: &inode, Links: &links, AllocatedBytes: &allocated}
	if kind == listing.KindFile {
		entry.Size = &size
	}
	return entry
}

// observeScoped observes paths, the first addressed, from a listing of the
// folder scope holding entries, as a refresh from it named reads them.
func observeScoped(t *testing.T, scope string, entries []listing.Entry, paths ...string) []observation.TargetResult {
	t.Helper()
	inventory := scopeOnlyLister{scope: []byte(scope), entries: entries}
	lister, err := newScopedLister(t.Context(), inventory, []byte(scope))
	if err != nil {
		t.Fatal(err)
	}

	listed := localfs.Inventory{Lister: lister, ListedAt: time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)}
	results, err := localfs.ObserveInventory(t.Context(), listed, observation.Target{Path: paths[0]}, paths, "test")
	if err != nil {
		t.Fatalf("observe %v = %v", paths, err)
	}
	return results
}

// A file in a listing of a folder two components deep is read without a
// question above the folder: the device of each folder on the way to it
// starts at the scoped folder.
func TestAListingOfANestedPrefixIsAskedNothingAboveIt(t *testing.T) {
	results := observeScoped(t, "lab/data/", []listing.Entry{
		scopedEntry("lab/data/", listing.KindDir, 1),
		scopedEntry("lab/data/file", listing.KindFile, 2),
		scopedEntry("lab/data/sub/", listing.KindDir, 3),
		scopedEntry("lab/data/sub/more", listing.KindFile, 4),
	}, "lab/data/file")

	if file := results[0]; !file.Meaningful || file.Result.Kind != observation.KindFile || file.Result.Exact == nil || file.Result.Exact.SizeBytes == nil || *file.Result.Exact.SizeBytes != 6 {
		t.Fatalf("lab/data/file = %+v, want the file found", file)
	}
}

// A listing of a folder that holds a file and no folder knows the root's
// device from the folder's own row: the folder is walked, and the file in
// it is found, not passed as below another device.
func TestAListingOfAFolderOfFilesKnowsItsDevice(t *testing.T) {
	results := observeScoped(t, "data/", []listing.Entry{
		scopedEntry("data/", listing.KindDir, 1),
		scopedEntry("data/a.txt", listing.KindFile, 2),
	}, "data", "data/a.txt")

	data, file := results[0], results[1]
	if !file.Meaningful || file.Result.Kind != observation.KindFile {
		t.Fatalf("data/a.txt = %+v, want the file found", file)
	}
	if !data.Meaningful || data.Result.Kind != observation.KindDirectory || data.Result.Coverage != observation.CoverageFull || data.Result.Stats == nil || data.Result.Stats.Count != 1 {
		t.Fatalf("data = %+v, want the folder walked on the root's device", data)
	}
}

// errAboveScope is the answer to any question outside the scope.
var errAboveScope = errors.New("the question lies outside the listing's scope")
