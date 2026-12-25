// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// TestAzureHierarchicalNamespaceRefused points a live refresh of a key
// prefix, through the source Varve opens, at a fake Azure Blob service whose
// storage account has a hierarchical namespace, or will not say which it has
// (Get Account Information is refused): the refresh is
// storage.ErrNotListable, and the walk sends no List Blobs request. The
// refresh's reachability probe is answered by the test (walkOnly), so the
// count is the walk's. The inventory listing's half is listingrun's
// TestAzureHierarchicalNamespaceListingFails.
func TestAzureHierarchicalNamespaceRefused(t *testing.T) {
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

			if err := refreshFakeAzure(t, server.URL); !errors.Is(err, storage.ErrNotListable) {
				t.Errorf("live refresh of d/ = %v, want storage.ErrNotListable", err)
			}
			if listings := account.fake.Listings.Load(); listings != 0 {
				t.Errorf("%d List Blobs requests, want none", listings)
			}
		})
	}
}

// TestAzureFlatAccountRefusalNotListable points swath at a fake Azure Blob
// service whose flat account refuses List Blobs, 400 or 409, with a message
// holding the words, or the whole diagnostic, of swath's namespace refusal:
// a live refresh fails as the provider's error, not as storage that is not
// listable.
func TestAzureFlatAccountRefusalNotListable(t *testing.T) {
	for _, refusal := range []struct {
		name    string
		status  int
		message string
	}{
		{"400", http.StatusBadRequest, "Invalid prefix: only flat accounts are listed/"},
		{"409", http.StatusConflict, "Azure Blob: account acct has a hierarchical namespace (Get Account Information); only flat accounts are listed"},
	} {
		t.Run(refusal.name, func(t *testing.T) {
			fake := swathtest.FakeAzureAccount{RefuseListing: refusal.message, RefuseStatus: refusal.status, Listings: new(atomic.Int32)}
			server := httptest.NewServer(fake)
			defer server.Close()

			err := refreshFakeAzure(t, server.URL)
			if err == nil || errors.Is(err, storage.ErrNotListable) {
				t.Errorf("live refresh of d/ = %v, want the provider's error, not storage.ErrNotListable", err)
			}
			if fake.Listings.Load() == 0 {
				t.Error("no List Blobs request, want the walk's")
			}
		})
	}
}

// refreshFakeAzure refreshes the key prefix d/ of az://acct/cont at
// endpoint through the live source Varve opens, and returns its error.
func refreshFakeAzure(t *testing.T, endpoint string) error {
	t.Helper()
	ctx := t.Context()
	location, options, err := storage.BucketRecord{Provider: storage.BucketProviderAzure, Namespace: "acct", Name: "cont"}.Source(true, "")
	if err != nil {
		t.Fatal(err)
	}
	options.Endpoint = endpoint
	lister, err := source.Open(ctx, location, options)
	if err != nil {
		t.Fatalf("open the live source: %v", err)
	}
	defer lister.Close()

	observer := &bucketObserver{lister: walkOnly{lister}, version: "test", provider: storage.BucketProviderAzure}
	limits := observation.Limits{MaxDuration: 30 * time.Second}
	_, err = observation.ObserveMany(ctx, observer, observation.Target{Path: "d/"}, []string{"d/"}, limits)
	return err
}

// walkOnly is a live lister whose Page, a refresh's reachability probe,
// answers an empty level without asking the store.
type walkOnly struct {
	swathsource.Lister
}

// Page answers an empty level.
func (walkOnly) Page(context.Context, listing.PageRequest) (listing.Page, error) {
	return listing.Page{}, nil
}
