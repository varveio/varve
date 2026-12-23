// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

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
		Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolS3), Settings: swathtest.NewStorageSettings(apiv1.NewS3Bucket{
			Bucket:      "logs--use1-az4--x-s3",
			Region:      "us-east-1",
			EndpointURL: &provider.URL,
			PathStyle:   new(true),
		}),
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
