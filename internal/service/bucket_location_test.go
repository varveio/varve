// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

func TestStorageUsageEstimatesAGCSBucketsStorageCost(t *testing.T) {
	ctx := context.Background()
	record := openV1Record(t)
	created, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{Slug: new("research"), Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: swathtest.NewStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"}), LiveListing: new(true)})
	settings, settingsErr := created.Storage.Settings.AsGCSSettings()
	if err != nil || settingsErr != nil || settings.Bucket != "fixture-gcs" || settings.Location != nil {
		t.Fatalf("addStorage = (%+v, %v), settings = (%+v, %v), want no location", created, err, settings, settingsErr)
	}
	id := swathtest.StorageIDOf(t, created.Storage)
	if err := record.ImportInUse(ctx, id.String(), swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))); err != nil {
		t.Fatal(err)
	}

	unpriced, err := record.Usage(ctx, id.String(), apiv1.GetUsageParams{})
	if err != nil {
		t.Fatal(err)
	}
	if unpriced.Pricing != nil || unpriced.EstimatedStorageCost == nil || unpriced.Subtree.FileCount == nil || unpriced.EstimatedStorageCost.UnpricedObjects != *unpriced.Subtree.FileCount {
		t.Fatalf("without a location: pricing %+v, cost %+v, subtree %+v, want every object unpriced", unpriced.Pricing, unpriced.EstimatedStorageCost, unpriced.Subtree)
	}

	location := apiv1.GCSPatch{Location: wire.Of("us-central1"), LocationType: wire.Of(string(apiv1.GCSLocationTypeRegion))}
	if _, err := record.UpdateStorage(ctx, id.String(), apiv1.StoragePatch{Kind: new(apiv1.StorageKindBucket), Protocol: new(apiv1.StorageProtocolGcs), Settings: patchStorageSettings(location)}); err != nil {
		t.Fatal(err)
	}
	result, err := record.Usage(ctx, id.String(), apiv1.GetUsageParams{})
	if err != nil {
		t.Fatal(err)
	}

	if result.Pricing == nil || result.Pricing.Service != "gcp-gcs" || result.Pricing.Region != "us-central1" || result.Pricing.Dimensions["location_type"] != "region" {
		t.Fatalf("pricing = %+v", result.Pricing)
	}
	// Every fixture object is STANDARD, at $0.02 per GiB-month in
	// us-central1, with no per-object charge.
	bytes := *result.Subtree.SizeBytes
	want := new(big.Rat).SetFrac64(bytes*2, 100<<30)
	total := result.EstimatedStorageCost
	if total == nil || total.MonthlyUsd == nil || *total.MonthlyUsd != want.FloatString(6) || total.BillableBytes != bytes || total.UnpricedObjects != 0 {
		t.Fatalf("total estimate = %+v, want %s for %d bytes", total, want.FloatString(6), bytes)
	}
}

// TestAddingABucketReadsNoProvider adds a Bucket of each provider through
// the production backend, live listing on and the GCS one without a
// location, with every provider client this process could build pointed at
// one loopback server: the S3 Bucket's own endpoint, the GCS emulator, the
// AWS and GCE metadata services. Adding a Bucket reads no provider, so the
// server sees no request.
func TestAddingABucketReadsNoProvider(t *testing.T) {
	var requests atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		t.Errorf("adding a Bucket sent %s %s", request.Method, request.URL)
		http.Error(writer, "no provider in this test", http.StatusForbidden)
	}))
	defer provider.Close()

	host := strings.TrimPrefix(provider.URL, "http://")
	t.Setenv("STORAGE_EMULATOR_HOST", host)
	t.Setenv("GCE_METADATA_HOST", host)
	t.Setenv("AWS_ENDPOINT_URL", provider.URL)
	t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", provider.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture")
	record := openV1Record(t)

	additions := []apiv1.CreateStorageRequest{
		{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolS3), Settings: swathtest.NewStorageSettings(apiv1.NewS3Bucket{Bucket: "fixture-s3", Region: "us-east-1", EndpointURL: new(provider.URL)}), LiveListing: new(true)},
		{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolS3), Settings: swathtest.NewStorageSettings(apiv1.NewS3Bucket{Bucket: "fixture-aws", Region: "us-east-1"}), LiveListing: new(true)},
		{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: swathtest.NewStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"}), LiveListing: new(true)},
		{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolAzureBlob), Settings: swathtest.NewStorageSettings(apiv1.NewAzureBlobContainer{Container: "fixture-azure", StorageAccount: "fixturestore"})},
	}
	for _, request := range additions {
		if _, err := record.AddStorage(t.Context(), request); err != nil {
			t.Fatalf("addStorage(%+v) error = %v", request, err)
		}
	}

	if got := requests.Load(); got != 0 {
		t.Fatalf("provider requests = %d, want 0", got)
	}
}
