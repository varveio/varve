// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"
	_ "github.com/varveio/swath/source/all"
)

// readBucketLocation reads where a Bucket is kept from its provider, with the
// Bucket's own access mode and profile.
func readBucketLocation(ctx context.Context, record BucketRecord) (BucketLocation, error) {
	address, options, err := record.Source(false, os.Getenv(GCSEmulatorVariable))
	if err != nil {
		return BucketLocation{}, err
	}
	bucket, err := source.Open(ctx, address, options)
	switch {
	case err != nil && ctx.Err() != nil:
		return BucketLocation{}, ctx.Err()
	case err != nil && record.Provider == BucketProviderGCS:
		return BucketLocation{}, &BucketUnreachableError{Reason: "access_denied", Err: err}
	case err != nil:
		return BucketLocation{}, locationFailure(err)
	}
	defer bucket.Close()

	var description source.Description
	if record.Provider == BucketProviderGCS {
		description, err = describeGCSLocation(ctx, bucket)
	} else {
		description, err = bucket.Describe(ctx)
	}
	switch {
	case err != nil && ctx.Err() != nil:
		return BucketLocation{}, ctx.Err()
	case err != nil:
		return BucketLocation{}, locationFailure(err)
	case record.Provider == BucketProviderGCS:
		return BucketLocation{Region: &description.Location, LocationType: &description.LocationKind, DualRegions: description.ExtraLocations}, nil
	case description.Location == "":
		return BucketLocation{}, nil
	}
	return BucketLocation{Region: &description.Location}, nil
}

// describeGCSLocation uses the former GCS client's context-bounded backoff:
// full jitter, with a ceiling that doubles from one second to 30 seconds.
func describeGCSLocation(ctx context.Context, bucket *source.Source) (source.Description, error) {
	for backoff := time.Second; ; backoff = min(2*backoff, 30*time.Second) {
		if err := ctx.Err(); err != nil {
			return source.Description{}, err
		}

		description, err := bucket.Describe(ctx)
		if err == nil {
			return description, nil
		}
		if !retryGCSPlacement(err) {
			return source.Description{}, err
		}

		timer := time.NewTimer(rand.N(backoff) + time.Nanosecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return source.Description{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func retryGCSPlacement(err error) bool {
	var dns *net.DNSError
	if errors.As(err, &dns) && dns.IsNotFound && !dns.IsTemporary && !dns.IsTimeout {
		return false
	}

	failure, ok := source.PlacementFailureDetails(err)
	if !ok {
		return false
	}
	if code := failure.Status; code != 0 {
		return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || (code >= 500 && code < 600)
	}

	// A body read that ends with io.ErrUnexpectedEOF is retried.
	// Other body-decoding errors stop the lookup.
	return failure.Transient && (failure.Class == source.FailureOther || failure.Class == source.FailureTimeout)
}

// locationFailure maps Swath's listing errors to Bucket lookup reasons.
func locationFailure(err error) error {
	reason := "network"
	switch {
	case errors.Is(err, listing.ErrNotFound):
		reason = "not_found"
	case errors.Is(err, listing.ErrAuth):
		reason = "access_denied"
	}
	return &BucketUnreachableError{Reason: reason, Err: err}
}
