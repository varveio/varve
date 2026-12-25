// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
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
