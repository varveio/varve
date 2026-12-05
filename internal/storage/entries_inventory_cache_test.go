// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

type pageInventory struct {
	Repository
	inventory *extid.Payload
	manifest  string
	reads     int
	stop      func() error
	records   []PathRecord
}

func (p *pageInventory) GetInventoryHandle(context.Context, extid.StorageID) (InventoryHandleRecord, bool, error) {
	return InventoryHandleRecord{InventoryID: p.inventory, ManifestSHA256: p.manifest}, true, nil
}

func (*pageInventory) GetBucketByID(context.Context, extid.Payload) (BucketRecord, error) {
	return BucketRecord{}, nil
}

func (p *pageInventory) ListRegistrationsForPaths(context.Context, extid.StorageID, []string) ([]PathRecord, error) {
	return p.records, nil
}

func (*pageInventory) ListTagsForPaths(context.Context, extid.StorageOrMachineID, []string) ([]TagRecord, error) {
	return nil, nil
}

func (p *pageInventory) ListBucketChildren(_ context.Context, _ BucketRecord, req BucketChildrenRequest) (BucketChildrenResult, error) {
	p.reads++
	if p.stop != nil {
		return BucketChildrenResult{}, p.stop()
	}
	return BucketChildrenResult{Source: EntrySourceInventory, Items: []BucketChild{
		{Path: req.Scope + "a/", Type: EntryKindPrefix, ListingStats: &ListingStats{Count: 3, Bytes: new(int64(9))}},
		{Path: req.Scope + "b", Type: EntryKindObject, ExactBytes: new(int64(2)), ExactModifiedAt: new(time.Unix(10, 0))},
	}}, nil
}

func TestInventoryFolderCache(t *testing.T) {
	p := &pageInventory{manifest: "first"}
	s := New(p, Machine{}, Readers{Buckets: p}, nil, nil)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	list := func(ctx context.Context, path string, req EntriesRequest) EntryPage {
		t.Helper()
		page, err := s.ListEntries(ctx, id, path, req)
		if err != nil || page.Total == nil || *page.Total != 2 {
			t.Fatalf("list %q: total %v, error %v", path, page.Total, err)
		}
		return page
	}

	req := EntriesRequest{Sort: EntrySortName, Limit: 1}
	first := list(t.Context(), "", req)
	p.records = []PathRecord{{Path: "b"}}
	req.Cursor = first.NextCursor
	second := list(t.Context(), "", req)
	if len(second.Items) != 1 || second.Items[0].Registration == nil || second.Items[0].Registration.Path != "b" {
		t.Errorf("second page did not show the new registration: %+v", second.Items)
	}
	if p.reads != 1 {
		t.Errorf("two pages read the folder %d times, want 1", p.reads)
	}

	for _, sort := range []EntrySort{EntrySortName, EntrySortKind, EntrySortSizeBytes, EntrySortFileCount, EntrySortLastModifiedAt} {
		for _, descending := range []bool{false, true} {
			req := EntriesRequest{Sort: sort, Descending: descending, Limit: 1}
			first := list(t.Context(), "", req)
			req.Cursor = first.NextCursor
			second := list(t.Context(), "", req)
			req.Limit, req.Cursor = 2, nil
			whole := list(t.Context(), "", req)
			if !reflect.DeepEqual(append(first.Items, second.Items...), whole.Items) {
				t.Errorf("sort %s (descending %t): pages differ from the whole folder", sort, descending)
			}
		}
	}

	for i, path := range []string{"", "other/", ""} {
		prior := p.reads
		p.manifest = "second"
		list(t.Context(), path, EntriesRequest{Limit: 2})
		if p.reads != prior+1 {
			t.Errorf("change %d (%q) did not read the folder", i, path)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, stop := range []func() error{func() error { return errors.New("read failed") }, func() error { cancel(); return nil }} {
		p.stop = stop
		if _, err := s.ListEntries(ctx, id, "failed/", EntriesRequest{Limit: 2}); err == nil {
			t.Error("interrupted read succeeded")
		}
		p.stop = nil
		list(t.Context(), "failed/", EntriesRequest{Limit: 2})
		list(t.Context(), "", EntriesRequest{Limit: 2})
	}
}

// TestEntriesCursorKeepsToItsInventoryVersion: a cursor continues the
// version of the inventory it was issued from, and is INVALID_CURSOR once
// the same inventory is at another version: its rows may have moved.
func TestEntriesCursorKeepsToItsInventoryVersion(t *testing.T) {
	p := &pageInventory{inventory: &extid.Payload{7}, manifest: "first"}
	s := New(p, Machine{}, Readers{Buckets: p}, nil, nil)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	request := EntriesRequest{Sort: EntrySortName, Limit: 1}
	first, err := s.ListEntries(t.Context(), id, "", request)
	if err != nil || first.NextCursor == nil {
		t.Fatalf("first page = %+v, %v", first, err)
	}

	request.Cursor = first.NextCursor
	if _, err := s.ListEntries(t.Context(), id, "", request); err != nil {
		t.Fatalf("continuation at the same version = %v", err)
	}
	p.manifest = "second"
	_, err = s.ListEntries(t.Context(), id, "", request)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidCursor {
		t.Fatalf("continuation at another version = %v, want INVALID_CURSOR", err)
	}
}

type pricedPageInventory struct {
	pageInventory
	region string
	split  *ClassSplit
}

func (p *pricedPageInventory) GetBucketByID(context.Context, extid.Payload) (BucketRecord, error) {
	return BucketRecord{Provider: BucketProviderS3, Region: &p.region, LiveListing: true}, nil
}

func (p *pricedPageInventory) ListBucketChildren(_ context.Context, _ BucketRecord, req BucketChildrenRequest) (BucketChildrenResult, error) {
	p.split = req.Classes
	source := EntrySourceInventory
	items := []BucketChild{
		{Path: "a/", Type: EntryKindPrefix, ListingStats: &ListingStats{Count: 1, Bytes: new(int64(10))},
			Classes: []ClassBand{{Class: "STANDARD_IA", Below: 131072, Objects: 1, Bytes: 10}}},
		{Path: "b/", Type: EntryKindPrefix},
		{Path: "c/", Type: EntryKindPrefix, Classes: []ClassBand{{Class: "STANDARD_IA", Below: 131072, Objects: 1 << 62, Bytes: 10}}},
		{Path: "d", Type: EntryKindObject, ExactBytes: new(int64(2)),
			Classes: []ClassBand{{Class: "STANDARD", Below: 131072, Objects: 1, Bytes: 2}}},
	}
	if req.Live {
		source = EntrySourceLive
		// The provider's one-level listing has no totals below a prefix.
		items = []BucketChild{{Path: "a/", Type: EntryKindPrefix}, items[3]}
	}
	return BucketChildrenResult{Source: source, Items: items}, nil
}

func TestContentsPagePricing(t *testing.T) {
	p := &pricedPageInventory{pageInventory: pageInventory{manifest: "first"}, region: "us-east-1"}
	s := New(p, Machine{}, Readers{Buckets: p}, nil, nil)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	page, err := s.ListEntries(t.Context(), id, "", EntriesRequest{Sort: EntrySortName, Limit: 4})
	if err != nil {
		t.Fatal(err)
	}
	if p.split == nil || !reflect.DeepEqual(p.split.SizeBounds, []int64{131072}) {
		t.Fatalf("split = %+v, want a bound at 128 KiB", p.split)
	}
	if page.Pricing == nil || page.Pricing.Region != "us-east-1" || page.Pricing.Service != "aws-s3" {
		t.Fatalf("pricing = %+v", page.Pricing)
	}
	if len(page.Items) != 4 {
		t.Fatalf("page has %d items, want 4", len(page.Items))
	}
	priced := page.Items[0]
	if priced.Cost == nil || priced.Cost.MonthlyUSD == nil || priced.Cost.BillableBytes != 131072 ||
		priced.Cost.UnpricedObjects != 0 || priced.ObjectsAtMinimum != 1 {
		t.Fatalf("priced row = %+v, want one object billed at 128 KiB", priced)
	}
	if page.Items[1].Cost != nil || page.Items[2].Cost != nil {
		t.Fatal("a row without bands or with overflowing bytes was priced")
	}

	object := page.Items[3]
	if object.Kind != EntryKindObject || object.Cost == nil || object.Cost.BillableBytes != 2 || object.ObjectsAtMinimum != 0 {
		t.Fatalf("object estimate = %+v, want 2 billable bytes", object)
	}

	request := EntriesRequest{Sort: EntrySortName, Limit: 1}
	first, err := s.ListEntries(t.Context(), id, "", request)
	if err != nil || first.NextCursor == nil || !reflect.DeepEqual(first.Pricing, page.Pricing) || !reflect.DeepEqual(first.Items[0].Cost, priced.Cost) {
		t.Fatalf("first page = %+v, %v", first, err)
	}

	p.region = "us-west-2"
	request.Cursor = first.NextCursor
	_, err = s.ListEntries(t.Context(), id, "", request)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidCursor {
		t.Fatalf("continuation after price change = %v, want INVALID_CURSOR", err)
	}

	request.Cursor = nil
	request.Source = new(EntrySourceLive)
	request.Limit = 4
	live, err := s.ListEntries(t.Context(), id, "", request)
	if err != nil || live.Pricing == nil || live.Pricing.Region != p.region || p.split == nil || len(live.Items) != 2 ||
		live.Items[0].Cost != nil || live.Items[1].Cost == nil || live.Items[1].Cost.BillableBytes != 2 {
		t.Fatalf("live page = %+v, %v, want current pricing on the object alone", live, err)
	}
}
