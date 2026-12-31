// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"strings"
	"testing"

	"github.com/varveio/swath/report"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// TestBucketAddressHidesNoCredential adds a Bucket by an address whose name has
// a colon or an escape. Only a tenant's bucket at the endpoint of its store is
// taken, and no refusal repeats the address.
func TestBucketAddressHidesNoCredential(t *testing.T) {
	const (
		store     = "https://rgw.example"
		amazon    = "https://s3.eu-west-1.amazonaws.com"
		malformed = `"uri" must be s3://BUCKET, without a port, a credential or a percent-encoded character`
		tenant    = `"uri" names a tenant's bucket, TENANT:BUCKET, which needs the endpoint of the store that has the tenant`
	)
	for _, test := range []struct{ uri, endpoint, refused string }{
		{uri: "s3://tenant:photos", endpoint: store},
		{uri: "s3://tenant:photos", refused: tenant},
		{uri: "s3://tenant:photos", endpoint: amazon, refused: tenant},
		{uri: "s3://minio:SECRET", endpoint: store, refused: malformed},
		{uri: "s3://AKIAIOSFODNN7EXAMPLE:secret", endpoint: store, refused: malformed},
		{uri: "s3://photos:9000", endpoint: store, refused: malformed},
		{uri: "s3://photos:9000", refused: malformed},
		{uri: "s3://user%3ASECRET%40photos", endpoint: store, refused: malformed},
		{uri: "gs://photos:SECRET", refused: `"uri" must be gs://BUCKET, without a port, a credential or a percent-encoded character`},
		{uri: "az://account:SECRET/photos", refused: `"uri" must be az://ACCOUNT/CONTAINER, without a port, a credential or a percent-encoded character`},
	} {
		options := map[string]string{}
		if strings.HasPrefix(test.uri, "s3:") {
			options[storage.OptionRegion] = "eu-west-1"
		}
		if test.endpoint != "" {
			options[storage.OptionEndpointURL] = test.endpoint
		}
		bucket, err := storage.ParseBucketURIWithOptions(test.uri, options)
		if err == nil {
			_, err = bucket.Record()
		}
		checkAddressRefusal(t, test.uri+" at "+test.endpoint, err, "uri", test.refused)
	}
}

// TestReportLocationHidesNoCredential refuses a report's address that may hold a
// credential in the words of a listing's, and any other in Varve's words, naming
// the member.
func TestReportLocationHidesNoCredential(t *testing.T) {
	const credential = `"report.location" has a query, a fragment, a port or a credential`
	for _, test := range []struct{ format, location, endpoint, refused string }{
		{format: "s3-inventory", location: "s3://reports/manifest.json"},
		{format: "s3-inventory", location: "s3://reports/manifest.json?X-Amz-Signature=SECRET", refused: credential},
		{format: "s3-inventory", location: "s3://reports/manifest.json%3FX-Amz-Signature=SECRET", refused: credential},
		{format: "s3-inventory", location: "s3://reports/manifest.json#token=SECRET", refused: credential},
		{format: "s3-inventory", location: "s3://reports:9000/manifest.json", refused: credential},
		{format: "s3-inventory", location: "s3://minio:SECRET/manifest.json", endpoint: "https://rgw.example", refused: credential},
		{format: "s3-inventory", location: "s3://tenant:reports/manifest.json", endpoint: "https://rgw.example"},
		{format: "s3-inventory", location: "s3://tenant:reports/manifest.json", refused: `"report.location" names a tenant's bucket, TENANT:BUCKET, which needs the endpoint of the store that has the tenant`},
		{format: "gcs-inventory", location: "gs://user:SECRET@reports/manifest.json", refused: credential},
		{format: "gcs-insights", location: "bq://example.com:logs.insights"},
		{format: "s3-metadata", location: "s3://reports/table", refused: `"report.location" is refused: want s3://BUCKET alone without a path`},
	} {
		options := map[string]string{}
		if test.format == "gcs-insights" {
			options["bucket"] = "photos"
		}
		if test.endpoint != "" {
			options[storage.OptionEndpointURL] = test.endpoint
		}
		_, err := storage.ValidateReportRequest(test.format, test.location, options, report.ValidationPolicy{AllowEndpointOverride: true}, "report.")
		checkAddressRefusal(t, test.format+" at "+test.location, err, "report.location", test.refused)
	}
}

// checkAddressRefusal checks that err is INVALID_REQUEST with field and the whole
// message, or nil where message is empty.
func checkAddressRefusal(t *testing.T, name string, err error, field, message string) {
	t.Helper()
	if message == "" {
		if err != nil {
			t.Errorf("%s = %v, want it taken", name, err)
		}
		return
	}
	refused, ok := err.(*apierr.Error)
	if !ok || refused.Code() != apierr.CodeInvalidRequest || refused.Details()["field"] != field || refused.Message() != message {
		t.Errorf("%s = %v, want INVALID_REQUEST of %s: %s", name, err, field, message)
	}
}
