// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"bytes"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
)

// TestAzureHierarchicalNamespaceListingFails points swath, as Varve sets it
// up, at a fake Azure Blob service whose storage account has a hierarchical
// namespace, or will not say which it has (Get Account Information is
// refused): an inventory of the container ends failed, not_listable, with no
// output and no List Blobs request. The live refresh's half is listingread's
// TestAzureHierarchicalNamespaceRefused.
func TestAzureHierarchicalNamespaceListingFails(t *testing.T) {
	for _, account := range []struct {
		name string
		fake swathtest.FakeAzureAccount
	}{
		{"hierarchical", swathtest.FakeAzureAccount{Hierarchical: true, Listings: new(atomic.Int32)}},
		{"untold", swathtest.FakeAzureAccount{RefuseInformation: true, Listings: new(atomic.Int32)}},
		{"untold, multiline", swathtest.FakeAzureAccount{RefuseInformation: true, InformationMessage: "This request is not authorized.\nRequestId:fake\nTime:2024-01-01T00:00:00Z", Listings: new(atomic.Int32)}},
	} {
		t.Run(account.name, func(t *testing.T) {
			server := httptest.NewServer(account.fake)
			defer server.Close()

			if outcome := listFakeAzure(t, server.URL); *outcome != (storage.ListingOutcome{Failed: true, Reason: "not_listable"}) {
				t.Errorf("inventory outcome = %+v, want failed, not_listable", *outcome)
			}
			if listings := account.fake.Listings.Load(); listings != 0 {
				t.Errorf("%d List Blobs requests, want none", listings)
			}
		})
	}
}

// listFakeAzure runs Varve's inventory listing of az://acct/cont against
// endpoint and returns the outcome Varve reads from swath's report. It
// fails the test if the listing wrote any output.
func listFakeAzure(t *testing.T, endpoint string) *storage.ListingOutcome {
	t.Helper()
	dir := t.TempDir()
	listing, err := swathlist.BucketListing(storage.BucketRefreshBinding{Provider: storage.BucketProviderAzure, StorageAccount: "acct", Name: "cont"}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	listing.Connection.Endpoint = endpoint
	listing.Output = filepath.Join(dir, "output")
	listing.Report = filepath.Join(dir, "report.json")

	var log bytes.Buffer
	swathlist.RunListing(t.Context(), listing, io.Discard, &log)
	report, err := swathlist.ReadReport(listing.Report)
	if err != nil || report == nil {
		t.Fatalf("read the report: %v (log %q)", err, log.String())
	}
	if _, err := os.Stat(listing.Output); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the listing wrote output (%v); log %q", err, log.String())
	}

	return workspaceEvidence{azure: true}.outcomeOf(*report)
}
