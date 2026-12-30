// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

type pageInventory struct {
	Store
	InventoryReader
	inventory *extid.Payload
	manifest  string
	reads     int
	checks    int
	stop      func() error
	records   []storage.PathRecord
}

func (p *pageInventory) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return storage.InventoryHandleRecord{InventoryID: p.inventory, ManifestSHA256: p.manifest}, true, nil
}

// ListSortableLevel admits every level, and CheckInventoryListing every
// listing: the fake's is small and never changes.
func (p *pageInventory) ListSortableLevel(ctx context.Context, bucket storage.BucketRecord, req BucketChildrenRequest) (BucketChildrenResult, error) {
	return p.ListBucketChildren(ctx, bucket, req)
}

func (p *pageInventory) CheckInventoryListing(context.Context, extid.StorageID, storage.InventoryHandleRecord) error {
	p.checks++
	return nil
}

func (*pageInventory) GetBucketByID(context.Context, extid.Payload) (storage.BucketRecord, error) {
	return storage.BucketRecord{}, nil
}

func (p *pageInventory) ListRegistrationsForPaths(context.Context, extid.StorageID, []string) ([]storage.PathRecord, error) {
	return p.records, nil
}

func (*pageInventory) ListTagsForPaths(context.Context, extid.StorageOrMachineID, []string) ([]storage.TagRecord, error) {
	return nil, nil
}

func (p *pageInventory) ListBucketChildren(_ context.Context, _ storage.BucketRecord, req BucketChildrenRequest) (BucketChildrenResult, error) {
	p.reads++
	if p.stop != nil {
		return BucketChildrenResult{}, p.stop()
	}
	return pageOf(storage.EntrySourceInventory, []BucketChild{
		{Path: req.Scope + "a/", Type: EntryKindPrefix, ListingStats: &storage.ListingStats{Count: 3, Bytes: new(int64(9))}},
		{Path: req.Scope + "b", Type: EntryKindObject, ExactBytes: new(int64(2)), ExactModifiedAt: new(time.Unix(10, 0))},
	}, req), nil
}

// pageOf is the page of items that req asks for: Limit of them from the
// index its cursor holds.
func pageOf(source storage.EntrySource, items []BucketChild, req BucketChildrenRequest) BucketChildrenResult {
	start := 0
	if req.Cursor != nil {
		start, _ = strconv.Atoi(*req.Cursor)
	}
	end := min(start+req.Limit, len(items))
	result := BucketChildrenResult{Source: source, Items: items[start:end]}
	if end < len(items) {
		result.NextCursor = new(strconv.Itoa(end))
	}
	return result
}

func TestInventoryFolderCache(t *testing.T) {
	p := &pageInventory{manifest: "first"}
	s := newTestService(p, Readers{Buckets: p}, nil)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	list := func(ctx context.Context, path string, req EntriesRequest) EntryPage {
		t.Helper()
		page, err := s.ListEntries(ctx, id, path, req)
		// A page in name order is read alone, and knows the total only
		// when it is the whole level.
		pageAlone := (req.Sort == EntrySortName || req.Sort == "") && !req.Descending && (page.NextCursor != nil || req.Cursor != nil)
		if err != nil || !pageAlone && (page.Total == nil || *page.Total != 2) {
			t.Fatalf("list %q: total %v, error %v", path, page.Total, err)
		}
		return page
	}

	req := EntriesRequest{Sort: EntrySortKind, Descending: true, Limit: 1}
	first := list(t.Context(), "", req)
	p.records = []storage.PathRecord{{Path: "b"}}
	req.Cursor = first.NextCursor
	second := list(t.Context(), "", req)
	if len(second.Items) != 1 || second.Items[0].Registration == nil || second.Items[0].Registration.Path != "b" {
		t.Errorf("second page did not show the new registration: %+v", second.Items)
	}
	if p.reads != 1 || p.checks != 1 {
		t.Errorf("two pages read the folder %d times and checked it %d, want 1 and 1", p.reads, p.checks)
	}

	for _, sort := range []EntrySort{EntrySortName, EntrySortKind, EntrySortFileSize, EntrySortFiles, EntrySortModified} {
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
		list(t.Context(), path, EntriesRequest{Sort: EntrySortKind, Limit: 2})
		if p.reads != prior+1 {
			t.Errorf("change %d (%q) did not read the folder", i, path)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, stop := range []func() error{func() error { return errors.New("read failed") }, func() error { cancel(); return nil }} {
		p.stop = stop
		if _, err := s.ListEntries(ctx, id, "failed/", EntriesRequest{Sort: EntrySortKind, Limit: 2}); err == nil {
			t.Error("interrupted read succeeded")
		}
		p.stop = nil
		list(t.Context(), "failed/", EntriesRequest{Sort: EntrySortKind, Limit: 2})
		list(t.Context(), "", EntriesRequest{Sort: EntrySortKind, Limit: 2})
	}
}

// TestEntriesCursorKeepsToItsInventoryVersion: a cursor continues the
// version of the inventory it was issued from, and is INVALID_CURSOR once
// the same inventory is at another version: its rows may have moved.
func TestEntriesCursorKeepsToItsInventoryVersion(t *testing.T) {
	p := &pageInventory{inventory: &extid.Payload{7}, manifest: "first"}
	s := newTestService(p, Readers{Buckets: p}, nil)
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

// sizedLevel is a Bucket priced in region whose level has folders with an
// object under each, and what one read of it took from the record.
type sizedLevel struct {
	pageInventory
	region  string
	figures storage.LevelFigures
	stored  map[string]int64
}

func (l *sizedLevel) GetBucketByID(context.Context, extid.Payload) (storage.BucketRecord, error) {
	return storage.BucketRecord{Provider: storage.BucketProviderS3, Options: map[string]string{"region": l.region}}, nil
}

func (l *sizedLevel) LevelFigures(context.Context, extid.StorageID, string, []string) (storage.LevelFigures, error) {
	return l.figures, nil
}

func (l *sizedLevel) ListSortableLevel(ctx context.Context, _ storage.BucketRecord, req BucketChildrenRequest) (BucketChildrenResult, error) {
	l.reads++
	var err error
	if l.stored, err = req.Stored(ctx, []string{"a/", "b/", "c/", "d/"}); err != nil {
		return BucketChildrenResult{}, err
	}
	result := BucketChildrenResult{Source: storage.EntrySourceInventory}
	for index, path := range []string{"a/", "b/", "c/", "d/"} {
		child := BucketChild{Path: path, Type: EntryKindPrefix, Navigable: true}
		if _, ok := l.stored[path]; !ok {
			child.ListingStats = &storage.ListingStats{Count: 1, Bytes: new(int64(10 * (index + 1))), ModifiedAt: new(time.Unix(int64(index), 0))}
			child.Classes = []ClassBand{{Class: "STANDARD", Objects: 1, Bytes: int64(10 * (index + 1))}}
		}
		result.Items = append(result.Items, child)
	}
	// Two objects of no length or time.
	for _, path := range []string{"e", "f"} {
		result.Items = append(result.Items, BucketChild{Path: path, Type: EntryKindObject})
	}
	return result, nil
}

// A sorted level takes a folder's totals from the record only where they
// have every figure an order needs and nothing that a sum would add, and
// orders entries with no figure last. Its next page takes the order the
// last was cut from. It is read again at other prices.
func TestSortedLevelTakesWholeStoredFigures(t *testing.T) {
	inventory := extid.Payload{7}
	at := time.Unix(100, 0).UTC()
	registration := func(path string, stats storage.StatsRecord) storage.PathRecord {
		return storage.PathRecord{Path: path, Observation: &storage.ObservationRecord{Source: storage.ObservationSourceInventory, InventoryID: &inventory, Run: "first", Stats: &stats}}
	}
	unsized := storage.LeftOut{UnsizedFiles: 1}
	l := &sizedLevel{pageInventory: pageInventory{inventory: &inventory, manifest: "first"}, region: "us-east-1", figures: storage.LevelFigures{Registrations: []storage.PathRecord{
		registration("a/", storage.StatsRecord{Count: 5, SizeBytes: new(int64(500)), ModifiedAt: &at}),
		registration("b/", storage.StatsRecord{Count: 6, SizeBytes: new(int64(600)), LeftOut: unsized}),
		registration("c/", storage.StatsRecord{Count: 7, ModifiedAt: &at, LeftOut: unsized}),
	}}}
	s := newTestService(l, Readers{Buckets: l}, nil)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	list := func(request EntriesRequest) (names []string, last EntryPage) {
		t.Helper()
		for {
			page, err := s.ListEntries(t.Context(), id, "", request)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range page.Items {
				names = append(names, string(item.Name))
			}
			if request.Cursor = page.NextCursor; page.NextCursor == nil {
				return names, page
			}
		}
	}

	// a/ has no estimate in the record, b/ no time; c/ has an object of no
	// length, of which a sum gives neither size nor estimate.
	for _, test := range []struct {
		request EntriesRequest
		want    []string
	}{
		{EntriesRequest{Sort: EntrySortSize, Limit: 1}, []string{"a/", "b/", "d/", "c/", "e", "f"}},
		{EntriesRequest{Sort: EntrySortSize, Descending: true, Limit: 2}, []string{"d/", "b/", "a/", "c/", "e", "f"}},
		{EntriesRequest{Sort: EntrySortModified, Limit: 4}, []string{"a/", "b/", "d/", "c/", "e", "f"}},
		{EntriesRequest{Sort: EntrySortModified, Descending: true, Limit: 5}, []string{"c/", "d/", "b/", "a/", "e", "f"}},
	} {
		if got, _ := list(test.request); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%+v = %q, want %q", test.request, got, test.want)
		}
	}
	if want := map[string]int64{"c/": 7}; l.reads != 1 || !reflect.DeepEqual(l.stored, want) {
		t.Errorf("%d reads took %v from the record, want one and %v", l.reads, l.stored, want)
	}

	request := EntriesRequest{Sort: EntrySortSize, Limit: 1}
	first, err := s.ListEntries(t.Context(), id, "", request)
	if err != nil {
		t.Fatal(err)
	}
	ordered := &s.inventoryFolder.last.ordered[0]
	request.Cursor = first.NextCursor
	if _, err := s.ListEntries(t.Context(), id, "", request); err != nil || &s.inventoryFolder.last.ordered[0] != ordered {
		t.Errorf("the next page sorted the level again (%v)", err)
	}
	l.region = "us-west-2"
	var failure *apierr.Error
	if _, err := s.ListEntries(t.Context(), id, "", request); !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidCursor {
		t.Errorf("a cursor of other prices = %v, want INVALID_CURSOR", err)
	}
	if _, page := list(EntriesRequest{Sort: EntrySortSize, Limit: 6}); page.Pricing.Region != "us-west-2" || l.reads != 2 {
		t.Errorf("at other prices the level is priced by %+v after %d reads, want a second", page.Pricing, l.reads)
	}
}

type pricedPageInventory struct {
	pageInventory
	region string
	split  *ClassSplit
}

func (p *pricedPageInventory) GetBucketByID(context.Context, extid.Payload) (storage.BucketRecord, error) {
	return storage.BucketRecord{Provider: storage.BucketProviderS3, Options: map[string]string{"region": p.region}, LiveListing: true}, nil
}

func (p *pricedPageInventory) ListBucketChildren(_ context.Context, _ storage.BucketRecord, req BucketChildrenRequest) (BucketChildrenResult, error) {
	p.split = req.Classes
	source := storage.EntrySourceInventory
	items := []BucketChild{
		{Path: "a/", Type: EntryKindPrefix, ListingStats: &storage.ListingStats{Count: 1, Bytes: new(int64(10))},
			Classes: []ClassBand{{Class: "STANDARD_IA", Below: 131072, Objects: 1, Bytes: 10}}},
		{Path: "b/", Type: EntryKindPrefix},
		{Path: "c/", Type: EntryKindPrefix, Classes: []ClassBand{{Class: "STANDARD_IA", Below: 131072, Objects: 1 << 62, Bytes: 10}}},
		{Path: "d", Type: EntryKindObject, ExactBytes: new(int64(2)),
			Classes: []ClassBand{{Class: "STANDARD", Below: 131072, Objects: 1, Bytes: 2}}},
	}
	if req.Live {
		source = storage.EntrySourceLive
		// The provider's one-level listing has no totals below a prefix.
		items = []BucketChild{{Path: "a/", Type: EntryKindPrefix}, items[3]}
	}
	return pageOf(source, items, req), nil
}

func TestContentsPagePricing(t *testing.T) {
	p := &pricedPageInventory{pageInventory: pageInventory{manifest: "first"}, region: "us-east-1"}
	s := newTestService(p, Readers{Buckets: p}, nil)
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
	request.Source = new(storage.EntrySourceLive)
	request.Limit = 4
	live, err := s.ListEntries(t.Context(), id, "", request)
	if err != nil || live.Pricing == nil || live.Pricing.Region != p.region || p.split == nil || len(live.Items) != 2 ||
		live.Items[0].Cost != nil || live.Items[1].Cost == nil || live.Items[1].Cost.BillableBytes != 2 {
		t.Fatalf("live page = %+v, %v, want current pricing on the object alone", live, err)
	}
}

// TestStoredTotalsAreOfTheVersionRead gives a registered path's stored
// totals to a page only when they were read from, or written into, the
// inventory version the page reads.
func TestStoredTotalsAreOfTheVersionRead(t *testing.T) {
	inventory, other := extid.Payload{7}, extid.Payload{8}
	handle := storage.InventoryHandleRecord{InventoryID: &inventory, ManifestSHA256: "first"}
	stats := &storage.StatsRecord{Count: 3}
	for _, test := range []struct {
		name        string
		observation *storage.ObservationRecord
		want        bool
	}{
		{"read from the version", &storage.ObservationRecord{Source: storage.ObservationSourceInventory, InventoryID: &inventory, Run: "first", Stats: stats}, true},
		{"read from another version", &storage.ObservationRecord{Source: storage.ObservationSourceInventory, InventoryID: &inventory, Run: "second", Stats: stats}, false},
		{"read from another inventory", &storage.ObservationRecord{Source: storage.ObservationSourceInventory, InventoryID: &other, Run: "first", Stats: stats}, false},
		{"written into the version", &storage.ObservationRecord{Source: storage.ObservationSourceLive, WrittenInto: &storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: "first"}, Stats: stats}, true},
		{"written into another version", &storage.ObservationRecord{Source: storage.ObservationSourceLive, WrittenInto: &storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: "second"}, Stats: stats}, false},
		{"read live", &storage.ObservationRecord{Source: storage.ObservationSourceLive, Stats: stats}, false},
		{"no totals", &storage.ObservationRecord{Source: storage.ObservationSourceInventory, InventoryID: &inventory, Run: "first"}, false},
		{"no observation", nil, false},
	} {
		got := storedTotals(&storage.PathRecord{Path: "a/", Observation: test.observation}, handle) != nil
		if got != test.want {
			t.Errorf("%s: stored totals given = %t, want %t", test.name, got, test.want)
		}
	}
}

// TestEntryCursorIsAuthenticated refuses a cursor whose page size was
// edited, as one issued for another request, and one a service given
// another cursor secret issued; a service given the same secret takes it.
func TestEntryCursorIsAuthenticated(t *testing.T) {
	p := &pageInventory{inventory: &extid.Payload{7}, manifest: "first"}
	given := func(secret []byte) *Service {
		t.Helper()
		s, err := New(p, Readers{Buckets: p, Placement: readsEveryBucket}, secret, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	secret := bytes.Repeat([]byte{1}, 32)
	s := given(secret)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	first, err := s.ListEntries(t.Context(), id, "", EntriesRequest{Sort: EntrySortKind, Limit: 1})
	if err != nil || first.NextCursor == nil {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(*first.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	edited := base64.RawURLEncoding.EncodeToString(bytes.Replace(raw, []byte(`"l":1`), []byte(`"l":2`), 1))
	_, err = s.ListEntries(t.Context(), id, "", EntriesRequest{Sort: EntrySortKind, Limit: 2, Cursor: &edited})
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidCursor {
		t.Fatalf("an edited cursor = %v, want INVALID_CURSOR", err)
	}

	same := given(secret)
	if _, err := same.ListEntries(t.Context(), id, "", EntriesRequest{Sort: EntrySortKind, Limit: 1, Cursor: first.NextCursor}); err != nil {
		t.Fatalf("a cursor of a service given the same secret = %v", err)
	}
	other := given(bytes.Repeat([]byte{2}, 32))
	_, err = other.ListEntries(t.Context(), id, "", EntriesRequest{Sort: EntrySortKind, Limit: 1, Cursor: first.NextCursor})
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidCursor {
		t.Fatalf("a cursor of a service given another secret = %v, want INVALID_CURSOR", err)
	}
}

// publicLevel is a record that holds no Bucket and a provider whose public
// Buckets each list one folder and one object at every level, and whose
// public GCS Buckets are kept in europe-west1.
type publicLevel struct {
	Store
	InventoryReader
}

func (publicLevel) PublicGCSLocation(context.Context, storage.BucketRecord) (storage.BucketLocation, error) {
	return storage.BucketLocation{Region: new("europe-west1"), LocationType: new("region")}, nil
}

func (publicLevel) ListBuckets(context.Context) ([]storage.BucketRecord, error) {
	return nil, nil
}

func (publicLevel) ListBucketChildren(_ context.Context, _ storage.BucketRecord, req BucketChildrenRequest) (BucketChildrenResult, error) {
	return pageOf(storage.EntrySourceLive, []BucketChild{
		{Path: req.Scope + "a/", Type: EntryKindPrefix, ListingStats: &storage.ListingStats{Count: 3, Bytes: new(int64(9))}},
		{Path: req.Scope + "b", Type: EntryKindObject, ExactBytes: new(int64(2)), ExactModifiedAt: new(time.Unix(10, 0))},
	}, req), nil
}

// TestPublicBucketEntriesPageOnWithTheirCursor pages the listing of a
// Bucket that is not recorded, read by its URI: the cursor of the first
// page reads the second.
func TestPublicBucketEntriesPageOnWithTheirCursor(t *testing.T) {
	s := newTestService(publicLevel{}, Readers{Buckets: publicLevel{}}, nil)
	request := EntriesRequest{Sort: EntrySortName, Limit: 1}
	var names []string
	for page := range 2 {
		read, err := s.ResolvePublicBucket(t.Context(), "s3://example-public/", nil)
		if err != nil {
			t.Fatal(err)
		}
		listed, err := read.Entries(t.Context(), request)
		if err != nil || len(listed.Items) != 1 {
			t.Fatalf("page %d = %+v, %v; want one entry", page+1, listed, err)
		}
		names = append(names, string(listed.Items[0].Name))
		request.Cursor = listed.NextCursor
	}
	if want := []string{"a/", "b"}; !reflect.DeepEqual(names, want) || request.Cursor != nil {
		t.Errorf("pages hold %q and end with cursor %v, want %q and none", names, request.Cursor, want)
	}
}

// TestPublicGCSEntriesArePricedWhereTheBucketIsKept prices a level of a
// public GCS Bucket by where the service's Bucket reader says it is kept,
// with no other reader.
func TestPublicGCSEntriesArePricedWhereTheBucketIsKept(t *testing.T) {
	s := newTestService(publicLevel{}, Readers{Buckets: publicLevel{}}, nil)
	read, err := s.ResolvePublicBucket(t.Context(), "gs://example-public/", nil)
	if err != nil {
		t.Fatal(err)
	}
	page, err := read.Entries(t.Context(), EntriesRequest{Sort: EntrySortName, Limit: 2})
	if err != nil || page.Pricing == nil || page.Pricing.Region != "europe-west1" {
		t.Fatalf("page priced by %+v, %v; want europe-west1's rates", page.Pricing, err)
	}
}
