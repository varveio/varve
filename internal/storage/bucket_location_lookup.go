// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"
	_ "github.com/varveio/swath/source/all"
)

// readBucketLocation reads GCS metadata and S3
// regions with the access mode and profile of the requested Bucket.
func readBucketLocation(ctx context.Context, record BucketRecord) (BucketLocation, error) {
	if record.Provider == BucketProviderGCS {
		return readGCSLocation(ctx, record.Name, record.Anonymous)
	}

	options := source.Options{Anonymous: record.Anonymous, S3: source.S3Options{Region: *record.Region, PathStyle: *record.UsePathStyle}}
	if record.EndpointURL != nil {
		options.Endpoint = *record.EndpointURL
	}
	if profile := record.ReadProfile(); profile != nil {
		options.S3.Profile = *profile
	}
	bucket, err := source.Open(ctx, "s3://"+record.Name, options)
	if err != nil {
		if ctx.Err() != nil {
			return BucketLocation{}, ctx.Err()
		}
		return BucketLocation{}, locationFailure(err)
	}
	defer bucket.Close()

	description, err := bucket.Describe(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return BucketLocation{}, ctx.Err()
		}
		return BucketLocation{}, locationFailure(err)
	}
	if description.Location == "" {
		return BucketLocation{}, nil
	}
	return BucketLocation{Region: &description.Location}, nil
}

// readGCSLocation reads bucket metadata with the requested access mode.
// The request supplies only the bucket name.
func readGCSLocation(ctx context.Context, bucket string, anonymous bool) (BucketLocation, error) {
	options := source.Options{Anonymous: anonymous}
	if host := os.Getenv("STORAGE_EMULATOR_HOST"); host != "" {
		if !strings.Contains(host, "://") {
			host = "http://" + host
		}
		endpoint, err := url.Parse(host)
		if err == nil {
			endpoint.Path = "/storage/v1/"
			host = endpoint.String()
		}
		options = source.Options{Endpoint: host, Anonymous: true}
	}
	bucketSource, err := source.Open(ctx, "gs://"+bucket, options)
	if err != nil {
		if ctx.Err() != nil {
			return BucketLocation{}, ctx.Err()
		}
		return BucketLocation{}, &BucketUnreachableError{Reason: "access_denied", Err: err}
	}
	defer bucketSource.Close()

	description, err := describeGCSLocation(ctx, bucketSource)
	if err != nil {
		if ctx.Err() != nil {
			return BucketLocation{}, ctx.Err()
		}
		return BucketLocation{}, err
	}

	return BucketLocation{
		Region:       &description.Location,
		LocationType: &description.LocationKind,
		DualRegions:  description.ExtraLocations,
	}, nil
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
			return source.Description{}, locationFailure(err)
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
