// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// ListingLocation is the one form in which a listing's address in an object
// store is stored and compared
// (api/v1/spec/api/commitInventory-record.md#store-the-location). Any other
// address is INVALID_REQUEST with the field location. The message for one with
// a query, a fragment or a credential echoes none of it.
func ListingLocation(location string) (string, error) {
	scheme, rest, found := strings.Cut(location, "://")
	if !found || scheme != "s3" && scheme != "gs" && scheme != "az" {
		return "", invalidLocation("is not an s3://, gs:// or az:// URI")
	}
	bucket, prefix, _ := strings.Cut(rest, "/")
	if strings.ContainsAny(rest, "?#") || strings.ContainsAny(bucket, "@:") {
		return "", invalidLocation("has a query, a fragment or a credential")
	}
	if bucket == "" {
		return "", invalidLocation("names no bucket")
	}
	if scheme == "az" {
		container, below, _ := strings.Cut(prefix, "/")
		if container == "" {
			return "", invalidLocation("names no container")
		}
		bucket, prefix = bucket+"/"+container, below
	}
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return scheme + "://" + bucket + "/" + prefix, nil
}

func invalidLocation(problem string) error {
	return apierr.New(apierr.CodeInvalidRequest, `"location" `+problem, map[string]any{"field": "location"})
}

// ReasonLocationNotAllowed is the reason for a location that no client of this
// server may name (Placement.ImportFrom).
const ReasonLocationNotAllowed = "location_not_allowed"

// checkNamed refuses location, in its one form, when the server's clients may
// not name it (api/v1/spec/api/commitInventory.md#what-a-client-may-name).
func (placement Placement) checkNamed(location string) error {
	if placement.itsOwnClient() {
		return nil
	}
	if from, err := ListingLocation(placement.ImportFrom); err == nil && strings.HasPrefix(location, from) {
		return nil
	}
	return apierr.New(apierr.CodeInvalidRequest, `"location" is not one that this server lets a client name`, map[string]any{
		"field":  "location",
		"reason": ReasonLocationNotAllowed,
	})
}

// ClientBucketError is why the server reads nothing at a location: it is
// inside a Bucket that only the server's clients read.
type ClientBucketError struct{ Bucket extid.Payload }

func (*ClientBucketError) Error() string {
	return "the listing is in a Bucket that only the client reads (reader client)"
}

func (inside *ClientBucketError) bucketID() string {
	return extid.ID{Type: extid.Bucket, Payload: inside.Bucket}.String()
}

// CheckListingRead refuses, as a *ClientBucketError, to read the listing at
// location, in its one form (ListingLocation), when only the server's clients
// read the Bucket that holds it. An S3 or Cloud Storage bucket is matched by
// its name alone, and an Azure one by account and container.
func (s *Service) CheckListingRead(ctx context.Context, location string) error {
	if s.Placement().itsOwnClient() {
		return nil
	}
	buckets, err := s.repository.ListBuckets(ctx)
	if err != nil {
		return err
	}
	for _, bucket := range buckets {
		if bucket.Reader == ReaderClient && strings.HasPrefix(location, BucketURI(bucket)+"/") {
			return &ClientBucketError{Bucket: bucket.ID}
		}
	}
	return nil
}
