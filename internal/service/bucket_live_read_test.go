// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	swath "github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// TestR2BucketIsReadLive reads a prefix of a Bucket at a Cloudflare R2
// endpoint live, as du and summary do, with no inventory in use. Swath
// lists it folder by folder, as it lists R2 (S3Compat r2), from a loopback
// store standing in for the endpoint, and both reads count every key under
// the prefix and none beside it.
func TestR2BucketIsReadLive(t *testing.T) {
	const endpoint = "https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"
	ctx := t.Context()
	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	provider := testobjectstore.New(t, "lake")
	for key, size := range map[string]int64{"logs/2026/a.log": 5, "logs/2026/b.log": 7, "logs/x": 3, "logs.txt": 11, "other/y": 13} {
		provider.Put(key, size, "STANDARD")
	}
	record := composeOver(store, store, testMachine(), localfs.NewSource("test"), home, "test", newCursorSecret(), listingread.Options{OpenLive: func(ctx context.Context, bucket storage.BucketRecord, _ bool) (swathsource.Lister, error) {
		if bucket.Endpoint() != endpoint {
			t.Errorf("a lister was opened at %v, want %s", bucket.Endpoint(), endpoint)
		}
		return swath.Open(ctx, "s3://"+bucket.Name, swath.Options{Endpoint: provider.URL, Anonymous: true, S3: swath.S3Options{Region: "auto", PathStyle: true, Compat: "r2"}})
	}})

	serve := wiredServer(t, record.backend())
	status, created := serve(http.MethodPost, "/api/v1/storage", `{"slug": "archive", "uri": "s3://lake", "options": {"region": "auto", "endpoint_url": "`+endpoint+`", "path_style": true}, "live_listing": true}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, created)
	}
	id, err := extid.ParseStorageID(swathtest.At(created, "storage.id").(string))
	if err != nil {
		t.Fatal(err)
	}

	usage, err := record.Explore.SummarizeLive(ctx, id, "logs/", explore.UsageQuery{}, time.Minute, false)
	if err != nil || usage.Subtree.Files != 3 || usage.Subtree.SizeBytes != 15 || usage.Truncated {
		t.Errorf("live usage of logs/ = %+v, %v; want 3 files of 15 bytes", usage.Subtree, err)
	}

	layouts, _, err := record.Explore.LivePathPatterns(ctx, id, "logs/", time.Minute, false)
	if err != nil || layouts.Total.Count != 3 || layouts.Total.Size != 15 {
		t.Errorf("live patterns of logs/ = %+v, %v; want 3 files of 15 bytes", layouts.Total, err)
	}
}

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
	created, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{
		URI: new("s3://example-gone"), Options: &apiv1.OptionValues{"region": "us-east-1", "endpoint_url": endpoint, "path_style": true},
		LiveListing: new(true),
	})
	if err != nil {
		t.Fatalf("create Bucket: %v", err)
	}
	id := swathtest.StorageIDOf(t, created.Storage)
	if _, err := record.Register(ctx, created.Storage.ID, apiv1.CreatePathRequest{Path: "a/", Refresh: new(false)}); err != nil {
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

// TestAnS3DirectoryBucketIsNotListed adds an S3 directory bucket whose
// endpoint is a loopback server that counts requests. A live listing of
// its root and a live refresh of a registered key or key prefix are
// STORAGE_NOT_LISTABLE, and the listing an inventory starts ends failed
// with LISTING_FAILED and the reason not_listable; none asks the provider
// anything.
func TestAnS3DirectoryBucketIsNotListed(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "nobody")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "nothing")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	var requests atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writer.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(provider.Close)

	ctx := t.Context()
	record := openV1Record(t)
	created, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{
		URI: new("s3://logs--use1-az4--x-s3"), Options: &apiv1.OptionValues{"region": "us-east-1", "endpoint_url": provider.URL, "path_style": true},
		LiveListing: new(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, created.Storage)

	_, err = record.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Source: new(storage.EntrySourceLive), Limit: 100})
	var refusal *apierr.Error
	want := map[string]any{"storage_id": id.String(), "protocol": "s3"}
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeStorageNotListable || !reflect.DeepEqual(refusal.Details(), want) {
		t.Errorf("live listEntries = %v, want STORAGE_NOT_LISTABLE with details %v", err, want)
	}

	for _, path := range []string{"key", "a/"} {
		if _, err := record.Register(ctx, created.Storage.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatalf("register %s: %v", path, err)
		}
		_, err := record.backend.Refresher.RefreshPath(ctx, id, path, storage.PathRefreshRequest{Source: new(storage.EntrySourceLive)})
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeStorageNotListable || !reflect.DeepEqual(refusal.Details(), want) {
			t.Errorf("live refresh of %s = %v, want STORAGE_NOT_LISTABLE with details %v", path, err, want)
		}
	}

	listed := record.ListInventory(t, created.Storage.ID)
	failure := listed.Error
	if listed.Status != apiv1.InventoryStatusFailed || failure == nil || failure.Code != "LISTING_FAILED" || failure.Details["reason"] != "not_listable" {
		t.Errorf("inventory = %s %+v, want failed with LISTING_FAILED not_listable", listed.Status, failure)
	}

	if asked := requests.Load(); asked != 0 {
		t.Errorf("the provider was asked %d requests, want none", asked)
	}
}
