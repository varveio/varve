// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// TestAGCSListingIsSentToTheChildsEmulator builds the listing of a GCS
// Bucket: it goes to the emulator the child's environment names, and to
// Google's service when that environment names none, whatever this
// process's names.
func TestAGCSListingIsSentToTheChildsEmulator(t *testing.T) {
	t.Setenv("STORAGE_EMULATOR_HOST", "parent.invalid:4443")
	target := storage.ListingTarget{Bucket: &storage.BucketRefreshBinding{Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "bucket"}, Anonymous: true}

	listing, err := (&listingProcess{}).listingDocument(target, 1, []string{"STORAGE_EMULATOR_HOST=child.invalid:4443"})
	if err != nil || listing.Connection.Endpoint != "http://child.invalid:4443/storage/v1/" {
		t.Fatalf("the listing in the child's environment = %+v, %v, want the child's emulator", listing, err)
	}
	listing, err = (&listingProcess{}).listingDocument(target, 1, nil)
	if err != nil || listing.Connection.Endpoint != "" {
		t.Fatalf("the listing in an environment with no emulator = %+v, %v, want Google's service", listing, err)
	}
}
