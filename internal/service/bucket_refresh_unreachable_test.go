// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// TestBucketRefreshEndsWhenTheProviderRefusesTheConnection refreshes a
// Bucket prefix whose endpoint is a loopback port where nothing listens.
// The refresh ends with STORAGE_UNREACHABLE, reason network, before the
// test's deadline, and publishes nothing.
func TestBucketRefreshEndsWhenTheProviderRefusesTheConnection(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "nobody")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "nothing")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	endpoint := "http://" + refusedLoopbackAddress(t)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	record := openV1Record(t)
	created, err := record.addStorage(ctx, apiv1.CreateStorageRequest{
		Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolS3), Settings: newStorageSettings(apiv1.NewS3Bucket{
			Bucket:      "example-gone",
			Region:      "us-east-1",
			EndpointURL: &endpoint,
			PathStyle:   new(true),
		}),
		LiveListing: new(true),
	})
	if err != nil {
		t.Fatalf("create Bucket: %v", err)
	}
	id := storageIDOf(t, created.Storage)
	if _, err := record.register(ctx, created.Storage.ID, apiv1.CreatePathRequest{Path: "a/", Refresh: new(false)}); err != nil {
		t.Fatalf("register a/: %v", err)
	}

	_, err = record.backend.Refresher.RefreshPath(ctx, id, "a/", storage.PathRefreshRequest{})
	if ctx.Err() != nil {
		t.Fatalf("refresh of a/ did not end before the deadline: %v", err)
	}
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageUnreachable || failure.Details()["reason"] != "network" {
		t.Fatalf("refresh of a/ = %v, want STORAGE_UNREACHABLE with reason network", err)
	}
	if observation := observationOf(t, record, id, "a/"); observation != nil {
		t.Fatalf("observation of a/ = %+v, want none published", observation)
	}
}

// refusedLoopbackAddress is a loopback address where nothing listens: a
// port the system gave a listener that is closed again.
func refusedLoopbackAddress(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

// TestBucketRefreshLeavesAThrottledProbeToTheWalk refreshes a Bucket
// prefix on a loopback S3 endpoint that answers the page asked beside the
// walk with 503 SlowDown and holds the walk's flat listing until that
// page has failed: the provider answered, so the walk decides, and the
// refresh observes the prefix's one object in full.
func TestBucketRefreshLeavesAThrottledProbeToTheWalk(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "nobody")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "nothing")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	probed := make(chan struct{})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("delimiter") != "" {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `<Error><Code>SlowDown</Code><Message>Please reduce your request rate.</Message></Error>`)
			return
		}
		select {
		case <-probed:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>example-busy</Name><Prefix>a/</Prefix><KeyCount>1</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated><Contents><Key>a/value</Key><LastModified>2026-01-01T00:00:00.000Z</LastModified><ETag>"e"</ETag><Size>3</Size><StorageClass>STANDARD</StorageClass></Contents></ListBucketResult>`)
	}))
	defer endpoint.Close()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	region := "us-east-1"
	lister, err := swathsource.Open(ctx, swathsource.Request{Bucket: &storage.BucketRecord{
		Provider:     storage.BucketProviderS3,
		Name:         "example-busy",
		Region:       &region,
		EndpointURL:  &endpoint.URL,
		UsePathStyle: new(true),
	}})
	if err != nil {
		t.Fatalf("open lister: %v", err)
	}
	defer func() { _ = lister.Close() }()
	observer := &bucketObserver{lister: probedLister{Lister: lister, probed: probed}, version: "test"}

	results, err := observation.ObserveMany(ctx, observer, observation.Target{Path: "a/"}, []string{"a/"}, observation.Limits{})
	if err != nil {
		t.Fatalf("refresh of a/ with a throttled probe = %v, want the walk's observation", err)
	}
	assertBucketResult(t, results[0], observation.KindPrefix, observation.CoverageFull, 1, 3)
}

// probedLister closes probed once its first page has been answered.
type probedLister struct {
	swathsource.Lister
	probed chan struct{}
}

// Page asks the store, then lets the walk the test holds go on.
func (lister probedLister) Page(ctx context.Context, request listing.PageRequest) (listing.Page, error) {
	defer close(lister.probed)
	return lister.Lister.Page(ctx, request)
}

// A redirect from a recorded endpoint needs Swath's region classification.
// A bare redirect can also come from the endpoint's proxy.
func TestRecordedBucketRedirects(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	for _, tc := range []struct {
		status         int
		region, reason string
	}{
		{301, "eu-west-1", "region_redirect"},
		{301, "", "network"},
		{307, "", "network"},
		{308, "", "network"},
	} {
		t.Run(fmt.Sprintf("%d/%s", tc.status, tc.region), func(t *testing.T) {
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") == "" {
					t.Error("expected a signed read")
				}
				w.Header().Set("X-Amz-Bucket-Region", tc.region)
				w.WriteHeader(tc.status)
				if tc.status == 301 {
					fmt.Fprint(w, "<Error><Code>PermanentRedirect</Code></Error>")
				}
			}))
			defer endpoint.Close()
			bucket := testBucketRecord()
			bucket.EndpointURL, bucket.UsePathStyle = &endpoint.URL, new(true)
			source := newListingSource(nil)
			defer source.Close()
			_, err := source.ListBucketChildren(t.Context(), bucket, explore.BucketChildrenRequest{ID: testBucketStorageID(), Limit: 1})
			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageUnreachable || failure.Details()["reason"] != tc.reason || tc.region != "" && failure.Details()["region"] != tc.region {
				t.Fatalf("redirect returned %v, want %s %s", err, tc.reason, tc.region)
			}
		})
	}
}
