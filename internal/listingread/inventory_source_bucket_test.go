// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

	"github.com/varveio/swath/reader"

	"github.com/varveio/varve/internal/storage"
)

// TestAListingIsOfABucketAsItsProtocolDescribesIt compares the source and
// schema of a listing with a Bucket of each protocol. Only a Bucket whose name
// is unique within a namespace alone is also compared by its URI, and a Bucket
// of a provider this binary does not know has no listing.
func TestAListingIsOfABucketAsItsProtocolDescribesIt(t *testing.T) {
	listing := func(kind, container, uri string) *reader.SourceInfo {
		info := &reader.SourceInfo{Kind: &kind, Container: &container}
		if uri != "" {
			info.URI = &uri
		}
		return info
	}
	for _, test := range []struct {
		name                string
		provider            storage.BucketProvider
		namespace, bucket   string
		listed              *reader.SourceInfo
		schema              reader.SchemaID
		sameSource, itsKind bool
	}{
		{"S3", "s3", "aws", "logs", listing("s3", "logs", ""), "swath/s3-objects/v1", true, true},
		{"S3, another bucket", "s3", "aws", "logs", listing("s3", "scans", ""), "swath/s3-objects/v1", false, true},
		{"GCS", "gcs", "gcs", "logs", listing("gcs", "logs", ""), "swath/gcs-objects/v1", true, true},
		{"Azure", "azblob", "media", "raw", listing("azure", "raw", "az://media/raw"), "swath/azure-objects/v1", true, true},
		{"Azure, another account", "azblob", "media", "raw", listing("azure", "raw", "az://other/raw"), "swath/azure-objects/v1", false, true},
		{"Azure, no account named", "azblob", "media", "raw", listing("azure", "raw", ""), "swath/azure-objects/v1", false, true},
		{"Vercel Blob", "vercel_blob", "vercel_blob", "store_a1B2", listing("vercel", "store_a1B2", "vercel://store_a1B2"), "swath/vercel-objects/v1", true, true},
		{"Vercel Blob, another store", "vercel_blob", "vercel_blob", "store_a1B2", listing("vercel", "store_a1b2", "vercel://store_a1b2"), "swath/vercel-objects/v1", false, true},
		{"Vercel Blob, an S3 listing", "vercel_blob", "vercel_blob", "store_a1B2", listing("s3", "store_a1B2", ""), "swath/s3-objects/v1", false, false},
		{"a provider not known", "r2", "r2", "logs", listing("r2", "logs", ""), "swath/s3-objects/v1", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := bucketInventorySource(test.provider, test.namespace, test.bucket)
			if err := source.acceptSource(reader.Metadata{Source: test.listed}); (err == nil) != test.sameSource {
				t.Errorf("source: %v, want accepted %v", err, test.sameSource)
			}
			if err := source.checkSchema(test.schema); (err == nil) != test.itsKind {
				t.Errorf("schema %s: %v, want accepted %v", test.schema, err, test.itsKind)
			}
		})
	}
}
