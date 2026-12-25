// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

// TestListingLocationIsAnAddress keeps a listing's address in each
// object store as given, an az:// one by its storage account and
// container, and refuses an address that names no bucket or container.
func TestListingLocationIsAnAddress(t *testing.T) {
	for location, want := range map[string]string{
		"s3://inventories/archive":                "s3://inventories/archive/",
		"s3://inventories":                        "s3://inventories/",
		"s3://inventories/a%20b":                  "s3://inventories/a%20b/",
		"gs://inventories/":                       "gs://inventories/",
		"az://mediastore/listings/2026-11-20":     "az://mediastore/listings/2026-11-20/",
		"az://mediastore/listings":                "az://mediastore/listings/",
		"az://mediastore/listings/media/a//b/../": "az://mediastore/listings/media/a//b/../",
	} {
		got, err := ListingLocation(location)
		if err != nil || got != want {
			t.Errorf("ListingLocation(%q) = %q, %v; want %q", location, got, err, want)
		}
	}

	for _, location := range []string{"az://", "az://mediastore", "az://mediastore/", "s3:///listing/", "https://mediastore/listings/"} {
		_, err := ListingLocation(location)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest || failure.Details()["field"] != "location" {
			t.Errorf("ListingLocation(%q) = %v, want INVALID_REQUEST of location", location, err)
		}
	}
}
