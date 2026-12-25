// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"
)

func TestGCSLocationRetryStopsAtDeadline(t *testing.T) {
	var requests atomic.Int32
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(metadata.Close)
	t.Setenv("STORAGE_EMULATOR_HOST", metadata.URL)

	const timeout = 500 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	start := time.Now()
	_, err := readBucketLocation(ctx, BucketRecord{Provider: BucketProviderGCS, Name: "example-results"})
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) || requests.Load() == 0 || elapsed > timeout+time.Second {
		t.Fatalf("lookup returned %v after %v and %d requests, want prompt deadline error after a request", err, elapsed, requests.Load())
	}
}

func TestGCSPlacementRetryFindsJoinedFailure(t *testing.T) {
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(metadata.Close)
	bucket, err := source.Open(t.Context(), "gs://example-results", source.Options{
		Endpoint: metadata.URL + "/storage/v1/", Anonymous: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bucket.Close() })

	_, err = bucket.Describe(t.Context())
	if !errors.Is(err, listing.ErrUnavailable) {
		t.Fatalf("Describe returned %v, want an unavailable placement failure", err)
	}
	wrapped := fmt.Errorf("describe bucket: %w", errors.Join(errors.New("metadata lookup failed"), err))
	if !retryGCSPlacement(wrapped) {
		t.Fatal("retryGCSPlacement returned false for joined HTTP 503")
	}
}

type placementWithoutStruct int

func (*placementWithoutStruct) Error() string { return "non-struct error" }

type placementWithoutStatus struct{}

func (*placementWithoutStatus) Error() string { return "error with no status" }

type placementWithStringStatus struct{ Status string }

func (*placementWithStringStatus) Error() string { return "error with string status" }

func TestGCSPlacementRetryRejectsUnknownErrors(t *testing.T) {
	for _, shape := range []struct {
		name string
		err  error
	}{
		{"non_struct", new(placementWithoutStruct)},
		{"missing_status", &placementWithoutStatus{}},
		{"wrong_status_kind", &placementWithStringStatus{}},
	} {
		t.Run(shape.name, func(t *testing.T) {
			if retryGCSPlacement(shape.err) {
				t.Fatalf("retryGCSPlacement returned true for %T", shape.err)
			}
		})
	}
}
