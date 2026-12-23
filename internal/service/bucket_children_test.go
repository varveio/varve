// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// TestListEntriesLiveBucketPrefixes lists slash-ending keys as levels.
func TestListEntriesLiveBucketPrefixes(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	page := func(request listing.PageRequest) (listing.Page, error) {
		switch string(request.Prefix) {
		case "object/":
			return listing.Page{Self: &listing.Entry{Key: request.Prefix, Kind: listing.KindObject}}, nil
		case "prefix/":
			page := swathtest.CompletedPage("", listing.Entry{Key: []byte("prefix/child"), Kind: listing.KindObject})
			page.Self = &listing.Entry{Key: request.Prefix, Kind: listing.KindObject}
			return page, nil
		default:
			return swathtest.CompletedPage(""), nil
		}
	}
	harness.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return lookupPageLister{
			PageLister: swathtest.PageLister{Answer: page},
			lookup: func(_ context.Context, key []byte) (listing.LookupResult, error) {
				t.Errorf("unexpected lookup of %q while listing a level", key)
				return listing.LookupResult{}, nil
			},
		}, nil
	})

	request := explore.EntriesRequest{Limit: 10, Source: new(storage.EntrySourceLive)}
	for path, want := range map[string]int{"": 0, "object/": 0, "missing/": 0, "prefix/": 1} {
		page, err := harness.inventories.ListEntries(t.Context(), id, path, request)
		if err != nil || page.Truncated || page.Total == nil || *page.Total != int64(want) || len(page.Items) != want {
			t.Errorf("entries of %q = %v, %v, want %d items", path, page.Items, err, want)
		}
	}
}

func TestListEntriesInventoryBucketMissingPrefix(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathtest.Dataset(t, swathtest.S3Objects))

	for _, path := range []string{"zz-empty/", "a/nothing/"} {
		_, err := harness.inventories.ListEntries(t.Context(), id, path, explore.EntriesRequest{Limit: 10})
		assertMissingBucketPrefix(t, err, map[string]any{"path": path, "reason": "not_in_inventory"})
	}
}

func assertMissingBucketPrefix(t *testing.T, err error, details map[string]any) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath || failure.HTTPStatus() != 400 {
		t.Fatalf("missing prefix = %v, want INVALID_PATH (400)", err)
	}
	if !reflect.DeepEqual(failure.Details(), details) {
		t.Errorf("details = %v, want %v", failure.Details(), details)
	}
}

func TestListEntriesLiveBucketKeyLookup(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	for _, test := range swathtest.BucketKeyLookupCases {
		t.Run(test.Name, func(t *testing.T) {
			var keys []string
			harness.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
				return lookupPageLister{lookup: func(ctx context.Context, key []byte) (listing.LookupResult, error) {
					keys = append(keys, string(key))
					return test.Lookup(ctx, key)
				}}, nil
			})

			request := explore.EntriesRequest{Limit: 10, Source: new(storage.EntrySourceLive), MaxDuration: test.Budget}
			_, err := harness.inventories.ListEntries(t.Context(), id, "object", request)
			swathtest.AssertBucketKeyRefusal(t, err, "object", test.Present, false)
			if !reflect.DeepEqual(keys, []string{"object"}) {
				t.Errorf("looked up %q, want one exact lookup of object", keys)
			}
		})
	}

	t.Run("inventory requested without one in use", func(t *testing.T) {
		harness.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
			t.Fatal("opened live source for an inventory request")
			return nil, nil
		})
		request := explore.EntriesRequest{Limit: 10, Source: new(storage.EntrySourceInventory)}
		_, err := harness.inventories.ListEntries(t.Context(), id, "object", request)
		swathtest.AssertBucketKeyRefusal(t, err, "object", false, false)
	})
}

type lookupPageLister struct {
	swathtest.PageLister
	lookup func(context.Context, []byte) (listing.LookupResult, error)
}

func (lister lookupPageLister) Lookup(ctx context.Context, key []byte) (listing.LookupResult, error) {
	return lister.lookup(ctx, key)
}

// liveObjectLister pages one object, "live".
func liveObjectLister() swathtest.PageLister {
	return swathtest.PageLister{Answer: func(listing.PageRequest) (listing.Page, error) {
		return swathtest.CompletedPage("", listing.Entry{Key: []byte("live"), Kind: listing.KindObject}), nil
	}}
}
