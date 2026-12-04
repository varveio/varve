// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"testing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestRefreshBindingValidatesFiniteVariants(t *testing.T) {
	disk := testtemp.NewDisk(t)
	wantLocator := disk.Address.String()
	if err := (storage.RefreshBinding{}).Validate(); err == nil {
		t.Fatal("zero RefreshBinding is valid")
	}
	if _, err := storage.NewFilesystemRefreshBinding(""); err == nil {
		t.Fatal("empty Filesystem binding is valid")
	}

	filesystem, err := storage.NewFilesystemRefreshBinding(wantLocator)
	if err != nil {
		t.Fatal(err)
	}
	locator, ok := filesystem.FilesystemLocator()
	if err := filesystem.Validate(); err != nil || filesystem.Kind() != storage.RefreshBindingFilesystem || !ok || locator != wantLocator {
		t.Fatalf("Filesystem binding = (%d, %q, %v, %v), want locator %q", filesystem.Kind(), locator, ok, err, wantLocator)
	}
	if _, ok := filesystem.Bucket(); ok {
		t.Fatal("Filesystem binding exposed Bucket values")
	}

	if _, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: "unknown", Name: "archive", Region: stringPointer("region-1"), UsePathStyle: boolPointer(false)}); err == nil {
		t.Fatal("unknown Bucket provider is valid")
	}
	if _, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "", Region: stringPointer("region-1"), UsePathStyle: boolPointer(false)}); err == nil {
		t.Fatal("empty Bucket name is valid")
	}
	if _, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer(""), UsePathStyle: boolPointer(false)}); err == nil {
		t.Fatal("empty Bucket region is valid")
	}
}

func TestBucketRefreshBindingCopiesEndpoint(t *testing.T) {
	endpoint := "http://localhost:4566"
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("region-1"), EndpointURL: &endpoint, UsePathStyle: boolPointer(true)})
	if err != nil {
		t.Fatal(err)
	}
	endpoint = "changed"

	bucket, ok := binding.Bucket()
	if err := binding.Validate(); err != nil || binding.Kind() != storage.RefreshBindingBucket || !ok || bucket.EndpointURL == nil || *bucket.EndpointURL != "http://localhost:4566" {
		t.Fatalf("Bucket binding = (%d, %+v, %v, %v)", binding.Kind(), bucket, ok, err)
	}
	*bucket.EndpointURL = "mutated"
	bucket, _ = binding.Bucket()
	if *bucket.EndpointURL != "http://localhost:4566" {
		t.Fatalf("binding endpoint mutated through accessor: %q", *bucket.EndpointURL)
	}
	if _, ok := binding.FilesystemLocator(); ok {
		t.Fatal("Bucket binding exposed a Filesystem locator")
	}
}

func TestBucketRefreshBindingCarriesOnlyAnS3Profile(t *testing.T) {
	profile := "prod-read"
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("region-1"), UsePathStyle: boolPointer(false), AWSProfile: &profile})
	if err != nil {
		t.Fatal(err)
	}
	profile = "changed"
	bucket, _ := binding.Bucket()
	if err := binding.Validate(); err != nil || bucket.AWSProfile == nil || *bucket.AWSProfile != "prod-read" {
		t.Fatalf("S3 binding = (%+v, %v)", bucket, err)
	}

	if _, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("region-1"), UsePathStyle: boolPointer(false), AWSProfile: stringPointer("")}); err == nil {
		t.Fatal("empty AWS profile is valid")
	}
	if _, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderGCS, Name: "research", AWSProfile: stringPointer("prod-read")}); err == nil {
		t.Fatal("GCS binding with an AWS profile is valid")
	}
}
