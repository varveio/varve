// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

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
	"github.com/varveio/varve/internal/swathtest"
)

func TestBucketChildrenSourceListsLiveWithoutInventory(t *testing.T) {
	source := newListingSource(nil)
	modified := time.Date(2026, time.August, 16, 1, 2, 3, 0, time.FixedZone("east", 3600))
	size := int64(9)
	var requests []listing.PageRequest
	calls := 0
	source.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		calls++
		return swathtest.PageLister{Answer: func(request listing.PageRequest) (listing.Page, error) {
			requests = append(requests, request)
			return swathtest.CompletedPage("",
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

// TestRedirectRegion pins the diagnostic produced by Swath's internal S3
// client.Error, including its optional message and request ID, and the
// endpoint advice of a redirect from a Bucket's own endpoint.
func TestRedirectRegion(t *testing.T) {
	const redirect = "S3 301 PermanentRedirect"
	const advice = " (the bucket is in us-east-1: give --s3-region us-east-1)"
	for _, test := range []struct{ name, message, want string }{
		{"redirect", redirect + advice, "us-east-1"},
		{"redirect from an endpoint", redirect + " (the bucket is in us-east-1: give that region's --endpoint-url, and --s3-region us-east-1)", "us-east-1"},
		{"mismatched region from an endpoint", redirect + " (the bucket is in us-east-1: give that region's --endpoint-url, and --s3-region us-west-2)", ""},
		{"malformed authorization", "S3 400 AuthorizationHeaderMalformed: wrong region" + advice + " (request id scenario)", "us-east-1"},
		{"no advice", redirect, ""},
		{"ambiguous advice", redirect + ": elsewhere" + advice + advice, ""},
		{"mismatched region", redirect + " (the bucket is in us-east-1: give --s3-region us-west-2)", ""},
		{"invalid token", redirect + " (the bucket is in wrong region: give --s3-region wrong region)", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := RedirectRegion(test.message); got != test.want {
				t.Errorf("RedirectRegion(%q) = %q, want %q", test.message, got, test.want)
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
		swathtest.AssertBucketChildrenCode(t, err, test.want)
		if strings.Contains(err.Error(), "secret") {
			t.Fatalf("%s: error leaked provider details: %v", test.name, err)
		}
	}
}

func TestBucketChildrenSourceRejectsMixedCursorsAndKeepsLiveProducer(t *testing.T) {
	source := newListingSource(nil)
	var cursors []*string
	source.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return swathtest.RecordingLister(&cursors), nil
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
		swathtest.AssertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)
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
		return swathtest.RecordingLister(&cursors), nil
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
	swathtest.AssertBucketChildrenCode(t, err, apierr.CodeInvalidCursor)
	if providerCalls != 1 {
		t.Fatalf("forged cursor reached the provider: %d factory calls", providerCalls)
	}
}

// blockingPageLister's pages wait for their context to end.
type blockingPageLister struct {
	swathtest.PageLister
}

func (blockingPageLister) Page(ctx context.Context, _ listing.PageRequest) (listing.Page, error) {
	<-ctx.Done()
	return listing.Page{}, ctx.Err()
}

// failingLister opens a lister whose every page fails with err.
func failingLister(err error) func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
	return func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return swathtest.PageLister{Answer: func(listing.PageRequest) (listing.Page, error) {
			return listing.Page{}, err
		}}, nil
	}
}

func testBucketStorageID() extid.StorageID {
	return extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
}

func testBucketRecord() storage.BucketRecord {
	return storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "archive", Options: map[string]string{"region": "test", "path_style": "true"}, LiveListing: true}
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
		swathtest.AssertBucketChildrenCode(t, err, apierr.CodeStorageNotListable)
	}
}

// TestALiveReadOfAProtocolWithoutAnonymousReads refuses an unsigned read as a
// mistake of the request, before the provider is opened.
func TestALiveReadOfAProtocolWithoutAnonymousReads(t *testing.T) {
	source := &listingSource{openLive: failingLister(errors.New("opened"))}
	bucket := storage.BucketRecord{Provider: "vercel_blob", Namespace: "vercel_blob", Name: "store_a1B2", LiveListing: true}
	_, err := source.live(t.Context(), bucket, explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 1, Live: true, Anonymous: true}, bucketChildrenCursor{})
	swathtest.AssertBucketChildrenCode(t, err, apierr.CodeInvalidRequest)
}
