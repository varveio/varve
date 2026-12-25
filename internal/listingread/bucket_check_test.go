// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// TestCheckBucket reads one name of a Bucket and answers each way a provider
// fails it as a reason, with the region a redirect names.
func TestCheckBucket(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	for _, tc := range []struct {
		name         string
		status       int
		region, body string
		want         storage.BucketCheck
	}{
		{"read", 200, "", `<ListBucketResult><KeyCount>0</KeyCount><IsTruncated>false</IsTruncated></ListBucketResult>`, storage.BucketCheck{}},
		{"refused", 403, "", `<Error><Code>AccessDenied</Code></Error>`, storage.BucketCheck{Reason: "access_denied"}},
		{"missing", 404, "", `<Error><Code>NoSuchBucket</Code></Error>`, storage.BucketCheck{Reason: "not_found"}},
		{"elsewhere", 301, "eu-west-1", `<Error><Code>PermanentRedirect</Code></Error>`, storage.BucketCheck{Reason: "region_redirect", Suggested: map[string]string{"region": "eu-west-1"}}},
		{"elsewhere unnamed", 301, "", `<Error><Code>PermanentRedirect</Code></Error>`, storage.BucketCheck{Reason: "region_redirect"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Amz-Bucket-Region", tc.region)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer endpoint.Close()

			check, err := CheckLiveBucket(t.Context(), testBucketRecord().WithOption("endpoint_url", endpoint.URL))
			if err != nil || !reflect.DeepEqual(check, tc.want) {
				t.Errorf("check = %+v, %v, want %+v", check, err, tc.want)
			}
		})
	}

	directory := testBucketRecord()
	directory.Name = "logs--use1-az4--x-s3"
	if check, err := CheckLiveBucket(t.Context(), directory); err != nil || check.Reason != storage.ReasonNotListable {
		t.Errorf("check of a directory bucket = %+v, %v, want not_listable", check, err)
	}
}

// silentLister is a provider that never answers.
type silentLister struct{ swathsource.Lister }

func (silentLister) Close() error { return nil }

func (silentLister) Page(ctx context.Context, _ listing.PageRequest) (listing.Page, error) {
	<-ctx.Done()
	return listing.Page{}, ctx.Err()
}

// TestCheckBucketStopsWaiting ends a check of a silent provider after five
// seconds as network, and one its caller ended as that end.
func TestCheckBucketStopsWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		open := func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
			return silentLister{}, nil
		}

		start := time.Now()
		check, err := checkBucket(t.Context(), testBucketRecord(), open)
		if err != nil || check.Reason != "network" || time.Since(start) != 5*time.Second {
			t.Errorf("check = %+v, %v after %s, want network after 5s", check, err, time.Since(start))
		}

		ended, cancel := context.WithCancel(t.Context())
		cancel()
		if check, err := checkBucket(ended, testBucketRecord(), open); err != context.Canceled {
			t.Errorf("an ended check = %+v, %v, want context.Canceled", check, err)
		}
	})
}
