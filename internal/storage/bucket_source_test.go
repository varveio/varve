// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"testing"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/storage"
)

func TestBucketSource(t *testing.T) {
	region, endpoint, own, account := "eu-west-1", "http://127.0.0.1:9000", "audit", "prod-read"
	s3 := storage.BucketRecord{Provider: storage.BucketProviderS3, Name: "archive", Options: map[string]string{"region": region, "path_style": "false"}}
	atEndpoint := s3.WithOption("endpoint_url", endpoint).WithOption("path_style", "true")
	accountProfile := s3
	accountProfile.CloudAccountAWSProfile = &account
	ownProfile := accountProfile.WithOption("profile", own)
	recordedAnonymous := ownProfile
	recordedAnonymous.Anonymous = true
	gcs := storage.BucketRecord{Provider: storage.BucketProviderGCS, Name: "research"}
	publicGCS, err := storage.NewPublicBucketRecord(storage.NewBucket{Provider: storage.BucketProviderGCS, Name: "research"})
	if err != nil {
		t.Fatal(err)
	}
	azure := storage.BucketRecord{Provider: storage.BucketProviderAzure, Namespace: "fixtureacct", Name: "fixture-container"}

	for _, test := range []struct {
		name      string
		bucket    storage.BucketRecord
		anonymous bool
		emulator  string
		address   string
		options   source.Options
	}{
		{name: "S3", bucket: s3, address: "s3://archive", options: source.Options{S3: source.S3Options{Region: region}}},
		{name: "S3 at an endpoint", bucket: atEndpoint, address: "s3://archive", options: source.Options{Endpoint: endpoint, S3: source.S3Options{Region: region, PathStyle: true}}},
		{name: "S3 through its account's profile", bucket: accountProfile, address: "s3://archive", options: source.Options{S3: source.S3Options{Region: region, Profile: account}}},
		{name: "S3 through its own profile", bucket: ownProfile, address: "s3://archive", options: source.Options{S3: source.S3Options{Region: region, Profile: own}}},
		{name: "S3 anonymously", bucket: ownProfile, anonymous: true, address: "s3://archive", options: source.Options{Anonymous: true, S3: source.S3Options{Region: region}}},
		{name: "S3 recorded anonymous", bucket: recordedAnonymous, address: "s3://archive", options: source.Options{Anonymous: true, S3: source.S3Options{Region: region}}},
		{name: "GCS", bucket: gcs, address: "gs://research"},
		{name: "GCS emulator", bucket: gcs, emulator: "127.0.0.1:4443", address: "gs://research", options: source.Options{Endpoint: "http://127.0.0.1:4443/storage/v1/", Anonymous: true}},
		{name: "GCS emulator by URL", bucket: gcs, emulator: "https://127.0.0.1:4443", address: "gs://research", options: source.Options{Endpoint: "https://127.0.0.1:4443/storage/v1/", Anonymous: true}},
		{name: "public GCS is never at an emulator", bucket: publicGCS, emulator: "127.0.0.1:4443", address: "gs://research", options: source.Options{Anonymous: true}},
		{name: "Azure", bucket: azure, address: "az://fixtureacct/fixture-container", options: source.Options{Azure: source.AzureOptions{RefuseHNS: true}}},
		{name: "Azure anonymously", bucket: azure, anonymous: true, address: "az://fixtureacct/fixture-container", options: source.Options{Anonymous: true, Azure: source.AzureOptions{RefuseHNS: true}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			address, options, err := test.bucket.Source(test.anonymous, test.emulator)
			if err != nil || address != test.address || options != test.options {
				t.Errorf("Source() = %q, %+v, %v; want %q, %+v", address, options, err, test.address, test.options)
			}
		})
	}
}

func TestBucketSourceRefuses(t *testing.T) {
	for name, bucket := range map[string]storage.BucketRecord{
		"S3 without a region": {Provider: storage.BucketProviderS3, Name: "archive"},
		"an unknown provider": {Provider: "azure", Name: "archive"},
	} {
		if address, _, err := bucket.Source(false, ""); err == nil {
			t.Errorf("%s: Source() = %q, want an error", name, address)
		}
	}
}
