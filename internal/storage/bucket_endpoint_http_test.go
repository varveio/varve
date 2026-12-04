// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

func TestBucketEndpointPlainHTTPToAnyHostIsStoredWithItsScheme(t *testing.T) {
	service := testService(t)

	plain := s3Bucket("example-archive", "us-east-1")
	plain.EndpointURL = stringPointer("HTTP://MinIO.Lab.Example:9000/")
	created, added := addBucket(t, service, plain)
	if !added || created.EndpointURL == nil || *created.EndpointURL != "http://minio.lab.example:9000" {
		t.Fatalf("http endpoint stored as %v", created.EndpointURL)
	}

	secure := s3Bucket("example-archive", "us-east-1")
	secure.Slug = stringPointer("example-archive-https")
	secure.EndpointURL = stringPointer("https://minio.lab.example:9000")
	other, added := addBucket(t, service, secure)
	if !added || other.ID == created.ID {
		t.Fatalf("AddBucket(https) = (%+v, %v), want a second Bucket", other, added)
	}
	if other.EndpointURL == nil || *other.EndpointURL != *secure.EndpointURL {
		t.Fatalf("https endpoint stored as %v", other.EndpointURL)
	}

	found, err := storeOf(t, service).GetBucketByID(context.Background(), created.ID)
	if err != nil || found.EndpointURL == nil || *found.EndpointURL != "http://minio.lab.example:9000" {
		t.Fatalf("GetBucketByID(http) = (%+v, %v)", found, err)
	}
}

func TestBucketEndpointLinkLocalOrUnspecifiedIsRefusedBeforeAnyWrite(t *testing.T) {
	service := testService(t)
	ctx := context.Background()

	endpoints := []string{
		"http://169.254.169.254",
		"https://169.254.0.1:9000",
		"http://[fe80::1]",
		"https://[FE80::1%25eth0]:9000",
		"http://[febf::1]",
		"http://0.0.0.0:9000",
		"https://[::]",
		"http://[::%25lo]",
		"https://[::%25lo]",
		"http://[::ffff:169.254.169.254]",
		"http://[::ffff:0.0.0.0]",
		"http://[fd00:ec2::254]",
		"https://[FD00:EC2::254]:9000",
		"https://secret:hidden@169.254.169.254",
		"http://\uff11\uff16\uff19.\uff12\uff15\uff14.\uff11\uff16\uff19.\uff12\uff15\uff14",
	}
	for _, endpoint := range endpoints {
		bucket := s3Bucket("example-archive", "us-east-1")
		bucket.EndpointURL = &endpoint
		err := refusedBucket(t, service, bucket, apierr.CodeInvalidRequest)
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "hidden") {
			t.Fatalf("AddBucket(%q) error %q echoes user info", endpoint, err)
		}
	}

	buckets, err := storeOf(t, service).ListBuckets(ctx)
	if err != nil || len(buckets) != 0 {
		t.Fatalf("ListBuckets after refusals = (%+v, %v), want none", buckets, err)
	}
}

func TestBucketEndpointNonCanonicalNumericHostIsRefusedBeforeAnyWrite(t *testing.T) {
	service := testService(t)
	ctx := context.Background()

	for _, endpoint := range []string{
		"http://0251.0376.0251.0376",
		"http://0xa9fea9fe",
		"https://0XA9FEA9FE:9000",
		"http://2852039166",
		"http://169.254.169.254.",
		"http://169.254.43518",
		"http://0x7f.1",
		"https://127.0.0.1.:9000",
		"http://s3.example.0x",
		"https://\uff10\uff58\uff41\uff19\uff46\uff45\uff41\uff19\uff46\uff45:9000",
	} {
		bucket := s3Bucket("example-archive", "us-east-1")
		bucket.EndpointURL = &endpoint
		refusedBucket(t, service, bucket, apierr.CodeInvalidRequest)
	}

	buckets, err := storeOf(t, service).ListBuckets(ctx)
	if err != nil || len(buckets) != 0 {
		t.Fatalf("ListBuckets after refusals = (%+v, %v), want none", buckets, err)
	}
}

func TestBucketEndpointNearLinkLocalIsAdmitted(t *testing.T) {
	service := testService(t)

	for index, endpoint := range []string{
		"http://169.253.255.255",
		"http://169.255.0.1",
		"http://[fec0::1]",
		"http://127.0.0.1:9000",
		"http://[::1]:9000",
		"http://[fd00:ec2::253]",
		"https://link-local.example",
		"https://s3.example.com",
		"https://s3-1.example.com",
		"https://1.example.com.",
		"https://0x7f.example",
	} {
		bucket := s3Bucket("example-archive", "us-east-1")
		bucket.Slug = stringPointer(fmt.Sprintf("example-archive-%d", index))
		bucket.EndpointURL = &endpoint
		addBucket(t, service, bucket)
	}
}

func TestBucketAtPlainHTTPRemoteHostIsAddressedInThePath(t *testing.T) {
	service := testService(t)
	ctx := context.Background()

	add := func(slug, endpoint string, pathStyle *bool) storage.Resource {
		t.Helper()
		bucket := storage.NewBucket{
			Provider:  storage.BucketProviderS3,
			Name:      "example-archive",
			Slug:      stringPointer(slug),
			Region:    stringPointer("us-east-1"),
			PathStyle: pathStyle,
		}
		if endpoint != "" {
			bucket.EndpointURL = &endpoint
		}
		added, _, err := service.AddBucket(ctx, bucket)
		if err != nil {
			t.Fatalf("AddBucket(%q) = %v", endpoint, err)
		}
		return added
	}
	no, yes := false, true

	for _, test := range []struct {
		slug, endpoint string
		pathStyle      *bool
		want           bool
	}{
		{"remote-http", "http://minio.lab.example:9000", nil, true},
		{"remote-http-address", "http://192.0.2.7:9000", nil, true},
		{"remote-http-given", "http://other.lab.example:9000", &no, false},
		{"localhost-http", "http://localhost:9000", nil, false},
		{"loopback-http", "http://127.0.0.2:9000", nil, false},
		{"loopback-v6-http", "http://[::1]:9000", nil, false},
		{"remote-https", "https://minio.lab.example:9000", nil, false},
		{"remote-https-given", "https://other.lab.example:9000", &yes, true},
		{"aws", "", nil, false},
	} {
		got := add(test.slug, test.endpoint, test.pathStyle).Bucket
		if got.UsePathStyle == nil || *got.UsePathStyle != test.want {
			t.Errorf("AddBucket(%q, path style %v): path style %v, want %v", test.endpoint, test.pathStyle, got.UsePathStyle, test.want)
		}
	}

	repeated := add("remote-http", "http://minio.lab.example:9000", nil).Bucket
	if repeated.UsePathStyle == nil || !*repeated.UsePathStyle {
		t.Errorf("AddBucket again without path style: path style %v, want the stored true", repeated.UsePathStyle)
	}
}
