// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

func TestBucketChildrenSourceListsLiveWithoutInventory(t *testing.T) {
	source := newListingSource(nil)
	modified := time.Date(2026, time.August, 16, 1, 2, 3, 0, time.FixedZone("east", 3600))
	size := int64(9)
	var requests []listing.PageRequest
	calls := 0
	source.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		calls++
		return pageLister{page: func(request listing.PageRequest) (listing.Page, error) {
			requests = append(requests, request)
			return completedPage("",
				listing.Entry{Key: []byte("a/b"), Kind: listing.KindObject, Size: &size, LastModified: &modified},
				listing.Entry{Key: []byte("a/c/"), Kind: listing.KindPrefix},
			), nil
		}}, nil
	}

	result, err := source.ListBucketChildren(context.Background(), testBucketRecord(), explore.BucketChildrenRequest{ID: testBucketStorageID(), Scope: "a/", Limit: 7, MaxDuration: time.Second})
	if err != nil || calls != 1 {
		t.Fatalf("live children = (%#v, %v, calls=%d)", result, err, calls)
	}
	wantModified := modified.UTC()
	want := []explore.BucketChild{
		{Path: "a/b", Type: explore.EntryKindObject, ExactBytes: &size, ExactModifiedAt: &wantModified},
		{Path: "a/c/", Type: explore.EntryKindPrefix, Navigable: true},
	}
	if !reflect.DeepEqual(result.Items, want) || result.Source != storage.EntrySourceLive || result.Truncated || result.Total != nil || result.NextCursor != nil {
		t.Fatalf("live page = %#v, want items %#v", result, want)
	}
	wantRequest := listing.PageRequest{Prefix: []byte("a/"), Limit: 7}
	if len(requests) != 1 || !reflect.DeepEqual(requests[0], wantRequest) {
		t.Fatalf("page requests = %#v, want %#v", requests, wantRequest)
	}
}

// TestListEntriesLiveBucketPrefixes lists slash-ending keys as levels.
func TestListEntriesLiveBucketPrefixes(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	page := func(request listing.PageRequest) (listing.Page, error) {
		switch string(request.Prefix) {
		case "object/":
			return listing.Page{Self: &listing.Entry{Key: request.Prefix, Kind: listing.KindObject}}, nil
		case "prefix/":
			page := completedPage("", listing.Entry{Key: []byte("prefix/child"), Kind: listing.KindObject})
			page.Self = &listing.Entry{Key: request.Prefix, Kind: listing.KindObject}
			return page, nil
		default:
			return completedPage(""), nil
		}
	}
	harness.source.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return lookupPageLister{
			pageLister: pageLister{page: page},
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
	harness.importSwath(t, id, swathFixture(t, s3Fixture))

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
	for _, test := range bucketKeyLookupCases {
		t.Run(test.name, func(t *testing.T) {
			var keys []string
			harness.source.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
				return lookupPageLister{lookup: func(ctx context.Context, key []byte) (listing.LookupResult, error) {
					keys = append(keys, string(key))
					return test.lookup(ctx, key)
				}}, nil
			})

			request := explore.EntriesRequest{Limit: 10, Source: new(storage.EntrySourceLive), MaxDuration: test.budget}
			_, err := harness.inventories.ListEntries(t.Context(), id, "object", request)
			assertBucketKeyRefusal(t, err, "object", test.present, false)
			if !reflect.DeepEqual(keys, []string{"object"}) {
				t.Errorf("looked up %q, want one exact lookup of object", keys)
			}
		})
	}

	t.Run("inventory requested without one in use", func(t *testing.T) {
		harness.source.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
			t.Fatal("opened live source for an inventory request")
			return nil, nil
		})
		request := explore.EntriesRequest{Limit: 10, Source: new(storage.EntrySourceInventory)}
		_, err := harness.inventories.ListEntries(t.Context(), id, "object", request)
		assertBucketKeyRefusal(t, err, "object", false, false)
	})
}

type lookupPageLister struct {
	pageLister
	lookup func(context.Context, []byte) (listing.LookupResult, error)
}

func (lister lookupPageLister) Lookup(ctx context.Context, key []byte) (listing.LookupResult, error) {
	return lister.lookup(ctx, key)
}

var bucketKeyLookupCases = []struct {
	name    string
	present bool
	budget  time.Duration
	lookup  func(context.Context, []byte) (listing.LookupResult, error)
}{
	{name: "present", present: true, lookup: func(_ context.Context, key []byte) (listing.LookupResult, error) {
		return listing.LookupResult{State: listing.LookupPresent, Entry: &listing.Entry{Key: key, Kind: listing.KindObject}}, nil
	}},
	{name: "absent", lookup: func(context.Context, []byte) (listing.LookupResult, error) {
		return listing.LookupResult{State: listing.LookupAbsent}, nil
	}},
	{name: "failed", lookup: func(context.Context, []byte) (listing.LookupResult, error) {
		return listing.LookupResult{}, errors.New("private provider failure")
	}},
	{name: "refused", lookup: func(context.Context, []byte) (listing.LookupResult, error) {
		return listing.LookupResult{State: listing.LookupUnknown, Reason: listing.ErrAuth}, nil
	}},
	{name: "expired", budget: 200 * time.Millisecond, lookup: func(ctx context.Context, key []byte) (listing.LookupResult, error) {
		if _, bounded := ctx.Deadline(); !bounded {
			return listing.LookupResult{State: listing.LookupPresent, Entry: &listing.Entry{Key: key, Kind: listing.KindObject}}, nil
		}
		<-ctx.Done()
		// Even a successful answer after the deadline supplies no reason.
		return listing.LookupResult{State: listing.LookupPresent, Entry: &listing.Entry{Key: key, Kind: listing.KindObject}}, nil
	}},
}

func assertBucketKeyRefusal(t *testing.T, err error, key string, present, absentFromInventory bool) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath {
		t.Fatalf("refusal = %v, want INVALID_PATH", err)
	}
	details := map[string]any{"path": key}
	message := "the path is not a folder or key prefix that can be listed"
	if present {
		details["reason"] = "not_a_folder"
		message = "selected path is not a container"
	} else if absentFromInventory {
		details["reason"] = "not_in_inventory"
	}
	if !reflect.DeepEqual(failure.Details(), details) || failure.Message() != message {
		t.Errorf("refusal = %v, %q, want %v, %q", failure.Details(), failure.Message(), details, message)
	}
}

func TestBucketChildrenSourceTruncatesLivePageAtItsBudget(t *testing.T) {
	source := newListingSource(nil)
	source.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return blockingPageLister{}, nil
	}

	result, err := source.ListBucketChildren(context.Background(), testBucketRecord(), explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 1, MaxDuration: time.Millisecond})
	if err != nil || !result.Truncated || len(result.Items) != 0 || result.NextCursor != nil {
		t.Fatalf("budget page = (%#v, %v)", result, err)
	}
}

// TestRedirectRegion pins the diagnostic produced by Swath v0.5.0-rc.4's
// internal S3 client.Error, including its optional message and request ID.
func TestRedirectRegion(t *testing.T) {
	const redirect = "S3 301 PermanentRedirect"
	const advice = " (the bucket is in us-east-1: give --s3-region us-east-1)"
	for _, test := range []struct{ name, message, want string }{
		{"redirect", redirect + advice, "us-east-1"},
		{"malformed authorization", "S3 400 AuthorizationHeaderMalformed: wrong region" + advice + " (request id scenario)", "us-east-1"},
		{"no advice", redirect, ""},
		{"ambiguous advice", redirect + ": elsewhere" + advice + advice, ""},
		{"mismatched region", redirect + " (the bucket is in us-east-1: give --s3-region us-west-2)", ""},
		{"invalid token", redirect + " (the bucket is in wrong region: give --s3-region wrong region)", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := redirectRegion(test.message); got != test.want {
				t.Errorf("redirectRegion(%q) = %q, want %q", test.message, got, test.want)
			}
		})
	}
}

func TestBucketChildrenSourceSanitizesProviderErrors(t *testing.T) {
	source := newListingSource(nil)
	for _, test := range []struct {
		name string
		open func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error)
		want apierr.Code
	}{
		{
			name: "open",
			open: func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
				return nil, fmt.Errorf("%w: credential secret", listing.ErrAuth)
			},
			want: apierr.CodeStorageUnreachable,
		},
		{
			name: "page",
			open: failingLister(fmt.Errorf("%w: credential secret", listing.ErrUnavailable)),
			want: apierr.CodeStorageUnreachable,
		},
		{
			name: "page of no class",
			open: failingLister(errors.New("credential secret")),
			want: apierr.CodeUnavailable,
		},
		{
			name: "token",
			open: failingLister(fmt.Errorf("%w: credential secret", listing.ErrInvalidToken)),
			want: apierr.CodeInvalidCursor,
		},
	} {
		source.openLive = test.open
		_, err := source.ListBucketChildren(context.Background(), testBucketRecord(), explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 1})
		assertBucketChildrenCode(t, err, test.want)
		if strings.Contains(err.Error(), "secret") {
			t.Fatalf("%s: error leaked provider details: %v", test.name, err)
		}
	}
}

func TestBucketChildrenSourceRejectsMixedCursorsAndKeepsLiveProducer(t *testing.T) {
	source := newListingSource(nil)
	var cursors []*string
	source.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return recordingLister(&cursors), nil
	}
	request := explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 1}
	first, err := source.ListBucketChildren(context.Background(), testBucketRecord(), request)
	if err != nil || first.NextCursor == nil {
		t.Fatalf("first live page = (%#v, %v)", first, err)
	}
	request.Cursor = first.NextCursor
	if _, err := source.ListBucketChildren(context.Background(), testBucketRecord(), request); err != nil || len(cursors) != 2 || cursors[1] == nil || *cursors[1] != "inner" {
		t.Fatalf("live continuation = (%v, %#v)", err, cursors)
	}
	for _, bad := range []bucketChildrenCursor{
		{Version: bucketChildrenCursorVersion, Producer: "live", Bucket: testBucketStorageID().String(), Scope: "", Inventory: "run"},
		{Version: bucketChildrenCursorVersion, Producer: "cache", Bucket: testBucketStorageID().String(), Scope: "", ProviderCursor: "inner"},
		{Version: bucketChildrenCursorVersion - 1, Producer: "live", Bucket: testBucketStorageID().String(), Scope: "", ProviderCursor: "inner"},
	} {
		encoded, err := source.encodeCursor(bad)
		if err != nil {
			t.Fatal(err)
		}
		request.Cursor = &encoded
		_, err = source.ListBucketChildren(context.Background(), testBucketRecord(), request)
		assertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)
	}
}

func TestBucketChildrenSourcePropagatesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newListingSource(nil).ListBucketChildren(ctx, testBucketRecord(), explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 1})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled children = %v", err)
	}
}

func TestBucketChildrenSourceRejectsForgedCursorBeforeProducerDispatch(t *testing.T) {
	source := newListingSource(nil)
	var cursors []*string
	providerCalls := 0
	source.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		providerCalls++
		return recordingLister(&cursors), nil
	}
	request := explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 1}
	first, err := source.ListBucketChildren(context.Background(), testBucketRecord(), request)
	if err != nil || first.NextCursor == nil {
		t.Fatalf("first live page = (%#v, %v)", first, err)
	}
	plain, err := base64.RawURLEncoding.DecodeString(*first.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	var forged bucketChildrenCursor
	if err := json.Unmarshal(plain, &forged); err != nil {
		t.Fatal(err)
	}
	forged.ProviderCursor = "forged"
	plain, err = json.Marshal(forged)
	if err != nil {
		t.Fatal(err)
	}
	value := base64.RawURLEncoding.EncodeToString(plain)
	request.Cursor = &value
	_, err = source.ListBucketChildren(context.Background(), testBucketRecord(), request)
	assertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)
	if providerCalls != 1 {
		t.Fatalf("forged cursor reached the provider: %d factory calls", providerCalls)
	}
}

// pageLister answers Page through page. A test that uses it asks no other
// question but Close.
type pageLister struct {
	swathsource.Lister
	page func(listing.PageRequest) (listing.Page, error)
}

func (lister pageLister) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	return lister.page(request)
}

func (pageLister) Close() error {
	return nil
}

// blockingPageLister's pages wait for their context to end.
type blockingPageLister struct {
	pageLister
}

func (blockingPageLister) Page(ctx context.Context, _ listing.PageRequest) (listing.Page, error) {
	<-ctx.Done()
	return listing.Page{}, ctx.Err()
}

// liveObjectLister pages one object, "live".
func liveObjectLister() pageLister {
	return pageLister{page: func(listing.PageRequest) (listing.Page, error) {
		return completedPage("", listing.Entry{Key: []byte("live"), Kind: listing.KindObject}), nil
	}}
}

// recordingLister pages "one" and then "two", and records each page's
// token, nil for the first.
func recordingLister(cursors *[]*string) pageLister {
	return pageLister{page: func(request listing.PageRequest) (listing.Page, error) {
		if request.Token == "" {
			*cursors = append(*cursors, nil)
			return completedPage("inner", listing.Entry{Key: []byte("one"), Kind: listing.KindObject}), nil
		}
		token := request.Token
		*cursors = append(*cursors, &token)
		return completedPage("", listing.Entry{Key: []byte("two"), Kind: listing.KindObject}), nil
	}}
}

// failingLister opens a lister whose every page fails with err.
func failingLister(err error) func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
	return func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return pageLister{page: func(listing.PageRequest) (listing.Page, error) {
			return listing.Page{}, err
		}}, nil
	}
}

func completedPage(next string, entries ...listing.Entry) listing.Page {
	return listing.Page{Entries: entries, Next: next}
}

func testBucketStorageID() extid.StorageID {
	return extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
}

func testBucketRecord() storage.BucketRecord {
	region := "test"
	pathStyle := true
	return storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "archive", Region: &region, UsePathStyle: &pathStyle, LiveListing: true}
}

func assertBucketChildrenCode(t *testing.T, err error, want apierr.Code) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

// TestBucketChildrenSourceRefusesWhatItCannotRead lists live a Bucket of a
// provider this binary does not know, and one with a setting it does not
// know: each is STORAGE_NOT_LISTABLE, and the provider is never asked.
func TestBucketChildrenSourceRefusesWhatItCannotRead(t *testing.T) {
	unknown := testBucketRecord()
	unknown.Provider = "r2"
	unread := testBucketRecord()
	unread.UnreadSettings = true

	for _, bucket := range []storage.BucketRecord{unknown, unread} {
		source := newListingSource(nil)
		source.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
			t.Fatalf("the provider of %s was asked", bucket.Provider)
			return nil, nil
		}
		_, err := source.ListBucketChildren(t.Context(), bucket, explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 1})
		assertBucketChildrenCode(t, err, apierr.CodeStorageNotListable)
	}
}
