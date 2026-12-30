// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// ownListing is a listing in use whose files are Varve's own, read by a
// server that holds it open.
type ownListing struct {
	explorer *explore.Service
	id       extid.StorageID
	handle   storage.InventoryHandleRecord
	manifest string
}

// ownListings are the listings Varve keeps: one it made, a version of one it
// refreshed, and one it received.
func ownListings() map[string]func(*testing.T) ownListing {
	managed := func(t *testing.T, refresh bool) ownListing {
		record := newBucketRecord(t, swathtest.LakeObjects(), "a/b/")
		name := func(handle storage.InventoryHandleRecord) string {
			return filepath.Join(handle.Location, "manifest.json")
		}
		if refresh {
			record.Store.Put("a/b/new", 31, "STANDARD")
			record.Refresh(t, "a/b/")
			name = func(handle storage.InventoryHandleRecord) string {
				return swathtest.VersionFile(t, handle.Location, handle.ManifestSHA256)
			}
		}
		handle := record.Handle(t)
		if !handle.Managed {
			t.Fatalf("handle = %+v, want a managed listing", handle)
		}
		return ownListing{record.Lister.Backend.Explore, record.ID, handle, name(handle)}
	}
	return map[string]func(*testing.T) ownListing{
		"managed":   func(t *testing.T) ownListing { return managed(t, false) },
		"refreshed": func(t *testing.T) ownListing { return managed(t, true) },
		"received": func(t *testing.T) ownListing {
			record := openV1RecordAt(t, Home(t.TempDir()))
			id := swathtest.StorageIDOf(t, record.SwathTestBucket(t, "fixture-bucket"))
			if _, err := record.ImportListing(t.Context(), id.String(), swathtest.Import{Location: swathtest.KeyListing(t, swathtest.WideLevel())}); err != nil {
				t.Fatal(err)
			}
			handle, found, err := record.store.GetInventoryHandle(t.Context(), id)
			if err != nil || !found || !handle.Received {
				t.Fatalf("handle = %+v, %t, %v, want a received listing", handle, found, err)
			}
			return ownListing{record.backend.Explore, id, handle, filepath.Join(handle.Location, "manifest.json")}
		},
	}
}

// reads are a page, a level read for a sort and a usage report of the root.
func (listing ownListing) reads(ctx context.Context) map[string]error {
	_, page := listing.explorer.ListEntries(ctx, listing.id, "", explore.EntriesRequest{Limit: 5})
	_, sorted := listing.explorer.ListEntries(ctx, listing.id, "", explore.EntriesRequest{Limit: 5, Sort: explore.EntrySortSize})
	_, report := listing.explorer.Summarize(ctx, listing.id, "", explore.UsageQuery{Depth: 1})
	return map[string]error{"page": page, "sorted level": sorted, "usage": report}
}

func (listing ownListing) wantRead(t *testing.T) {
	t.Helper()
	for name, err := range listing.reads(t.Context()) {
		if err != nil {
			t.Fatalf("%s = %v", name, err)
		}
	}
}

// A listing of Varve's own that is open is read without reading its
// manifest again: what the file holds since is never looked at.
func TestAnOpenListingOfOurOwnIsReadWithoutItsManifest(t *testing.T) {
	for name, open := range ownListings() {
		t.Run(name, func(t *testing.T) {
			listing := open(t)
			listing.wantRead(t)
			if err := os.Chmod(listing.manifest, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(listing.manifest, []byte("no manifest"), 0o600); err != nil {
				t.Fatal(err)
			}
			listing.wantRead(t)
		})
	}
}

// A listing of Varve's own that is damaged under the server that holds it
// open is refused as one that cannot be read, a level already held included.
func TestADamagedListingOfOurOwnIsRefused(t *testing.T) {
	for damage, harm := range map[string]func(*testing.T, ownListing){
		"folder gone": func(t *testing.T, listing ownListing) {
			if err := os.Rename(listing.handle.Location, listing.handle.Location+".gone"); err != nil {
				testtemp.SkipOpenFolderRename(t, err)
				t.Fatal(err)
			}
		},
		"manifest gone": func(t *testing.T, listing ownListing) {
			if err := os.Remove(listing.manifest); err != nil {
				t.Fatal(err)
			}
		},
	} {
		for name, open := range ownListings() {
			t.Run(damage+"/"+name, func(t *testing.T) {
				listing := open(t)
				listing.wantRead(t)
				harm(t, listing)
				for _, err := range listing.reads(t.Context()) {
					swathtest.AssertUnusableInventory(t, err)
				}
			})
		}
	}
}

// Parts cut short under the server that holds their listing open never give
// other rows: a level it has read answers the same, from what it holds of
// the part, and one in a part it has not read is refused.
func TestATruncatedPartOfOurOwnListingIsRefused(t *testing.T) {
	listing := ownListings()["refreshed"](t)
	page := func(path string) (explore.EntryPage, error) {
		return listing.explorer.ListEntries(t.Context(), listing.id, path, explore.EntriesRequest{Limit: 5})
	}
	before, err := page("e/")
	if err != nil {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(listing.handle.Location, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".parquet") {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		return errors.Join(os.Chmod(path, 0o600), os.Truncate(path, info.Size()/2))
	}); err != nil {
		t.Fatal(err)
	}

	after, err := page("e/")
	if err != nil || !reflect.DeepEqual(after.Items, before.Items) {
		t.Errorf("level already read = %+v, %v, want %+v", after.Items, err, before.Items)
	}
	// The refresh wrote a/b/ in a part of its own.
	_, err = page("a/b/")
	swathtest.AssertUnusableInventory(t, err)
}
