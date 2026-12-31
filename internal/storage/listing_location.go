// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"regexp"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

var (
	bqProjectRe = regexp.MustCompile(`^([a-z0-9.-]+:)?[a-z][a-z0-9-]*[a-z0-9]$`)
	bqDatasetRe = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
)

// BQImportPrefix parses a BigQuery --allow-import-from prefix or source URI:
// either bq://PROJECT (dataset == "") or bq://PROJECT.DATASET.
func BQImportPrefix(raw string) (project, dataset string, ok bool) {
	rest, found := strings.CutPrefix(raw, "bq://")
	if !found || rest == "" || strings.ContainsAny(rest, "?#@/%") || strings.ContainsFunc(rest, func(r rune) bool { return r <= 0x20 || r == 0x7f }) {
		return "", "", false
	}
	if bqProjectRe.MatchString(rest) {
		return rest, "", true
	}
	if dot := strings.LastIndexByte(rest, '.'); dot > 0 && bqProjectRe.MatchString(rest[:dot]) && bqDatasetRe.MatchString(rest[dot+1:]) {
		return rest[:dot], rest[dot+1:], true
	}
	return "", "", false
}

// ValidImportFromPrefix reports whether raw is a valid --allow-import-from
// prefix: an s3://, gs:// or az:// prefix, or a bq://PROJECT[.DATASET] prefix.
func ValidImportFromPrefix(raw string) bool {
	if _, err := ListingLocation(raw); err == nil {
		return true
	}
	_, _, ok := BQImportPrefix(raw)
	return ok
}

// ListingLocation is the one form in which a listing's address in an object
// store is stored and compared
// (api/v1/spec/api/commitInventory-record.md#store-the-location). Any other
// address is INVALID_REQUEST with the field location. The message for one with
// a query, a fragment, a port or a credential echoes none of it.
func ListingLocation(location string) (string, error) {
	scheme, rest, found := strings.Cut(location, "://")
	if !found || scheme != "s3" && scheme != "gs" && scheme != "az" {
		return "", invalidLocation("is not an s3://, gs:// or az:// URI")
	}
	bucket, prefix, _ := strings.Cut(rest, "/")
	if strings.ContainsAny(rest, "?#") || SignedAddress(rest) || strings.Contains(bucket, "@") || HidesCredential(scheme, bucket) {
		return "", invalidLocation("has a query, a fragment, a port or a credential")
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

// isWholeBucketLocation reports whether canonical (from ListingLocation) names
// a whole bucket with no key prefix (s3://BUCKET/ or gs://BUCKET/).
func isWholeBucketLocation(canonical string) bool {
	scheme, rest, found := strings.Cut(canonical, "://")
	if !found || (scheme != "s3" && scheme != "gs") {
		return false
	}
	bucket, prefix, found := strings.Cut(rest, "/")
	return found && bucket != "" && prefix == ""
}

// checkReportLocation refuses a remote report location when the server's
// clients may not name it under Placement.ImportFrom.
//
// Manifest-based formats (s3-inventory, gcs-inventory) reference data-file
// shards across the report bucket, so --allow-import-from must authorize the
// whole report bucket (s3://BUCKET or gs://BUCKET) rather than a sub-bucket
// prefix.
func (placement Placement) checkReportLocation(formatName, location string) error {
	if placement.itsOwnClient() {
		return nil
	}
	if strings.HasPrefix(location, "bq://") {
		locProject, locDataset, locOK := BQImportPrefix(location)
		fromProject, fromDataset, fromOK := BQImportPrefix(placement.ImportFrom)
		if locOK && locDataset != "" && fromOK && locProject == fromProject && (fromDataset == "" || locDataset == fromDataset) {
			return nil
		}
		return apierr.New(apierr.CodeInvalidRequest, `"report.location" is not one that this server lets a client name`, map[string]any{
			"field":  "report.location",
			"reason": ReasonLocationNotAllowed,
		})
	}
	canonical, locErr := ListingLocation(location)
	from, fromErr := ListingLocation(placement.ImportFrom)
	if locErr == nil && fromErr == nil {
		if formatName == "s3-inventory" || formatName == "gcs-inventory" {
			if isWholeBucketLocation(from) && strings.HasPrefix(canonical, from) {
				return nil
			}
			if strings.HasPrefix(canonical, from) && !isWholeBucketLocation(from) {
				return apierr.New(apierr.CodeInvalidRequest, `"report.location" is in a report bucket this server allows only a part of: a manifest names data files across its bucket, so the server must allow the whole bucket`, map[string]any{
					"field":  "report.location",
					"reason": ReasonLocationNotAllowed,
				})
			}
		} else if strings.HasPrefix(canonical, from) {
			return nil
		}
	}
	return apierr.New(apierr.CodeInvalidRequest, `"report.location" is not one that this server lets a client name`, map[string]any{
		"field":  "report.location",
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
