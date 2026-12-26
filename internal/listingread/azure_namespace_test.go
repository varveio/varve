// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// TestAzureUnknownNamespaceRefused points a live refresh of a key prefix,
// through the source Varve opens, at a fake Azure Blob service whose storage
// account will not say which namespace it has (Get Account Information is
// refused): the refresh is
// storage.ErrNotListable, and the walk sends no List
// Blobs request but the one that looks for the namespace. The
// refresh's reachability probe is answered by the test (walkOnly), so the
// count is the walk's. The inventory listing's half is listingrun's
// TestAzureUnknownNamespaceListingFails.
func TestAzureUnknownNamespaceRefused(t *testing.T) {
	for _, account := range []struct {
		name string
		fake swathtest.FakeAzureAccount
	}{
		{"untold", swathtest.FakeAzureAccount{RefuseInformation: true, Listings: new(atomic.Int32)}},
		{"untold, multiline", swathtest.FakeAzureAccount{RefuseInformation: true, InformationMessage: "This request is not authorized.\nRequestId:fake\nTime:2024-01-01T00:00:00Z", Listings: new(atomic.Int32)}},
	} {
		t.Run(account.name, func(t *testing.T) {
			server := httptest.NewServer(account.fake)
			defer server.Close()

			if _, err := refreshFakeAzure(t, server.URL, "d/"); !errors.Is(err, storage.ErrNotListable) {
				t.Errorf("live refresh of d/ = %v, want storage.ErrNotListable", err)
			}
			if listings := account.fake.Listings.Load(); listings != 1 {
				t.Errorf("%d List Blobs requests, want the namespace probe alone", listings)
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
		{"400", http.StatusBadRequest, "Invalid prefix: --azure-assume-flat asserts a flat namespace/"},
		{"409", http.StatusConflict, "Azure Blob: account acct: cannot establish its namespace (403); --azure-assume-flat asserts a flat namespace"},
	} {
		t.Run(refusal.name, func(t *testing.T) {
			fake := swathtest.FakeAzureAccount{RefuseListing: refusal.message, RefuseStatus: refusal.status, Listings: new(atomic.Int32)}
			server := httptest.NewServer(fake)
			defer server.Close()

			_, err := refreshFakeAzure(t, server.URL, "d/")
			if err == nil || errors.Is(err, storage.ErrNotListable) {
				t.Errorf("live refresh of d/ = %v, want the provider's error, not storage.ErrNotListable", err)
			}
			if fake.Listings.Load() == 0 {
				t.Error("no List Blobs request, want the walk's")
			}
		})
	}
}

// TestAzureHierarchicalDirectories refreshes directories of an account with
// a hierarchical namespace: a directory's own object counts, so an empty
// one is an object, and one that is not there is absent.
func TestAzureHierarchicalDirectories(t *testing.T) {
	server := httptest.NewServer(swathtest.FakeAzureAccount{Hierarchical: true, Listings: new(atomic.Int32)})
	defer server.Close()

	for _, test := range []struct {
		path    string
		kind    observation.Kind
		objects int64
		bytes   int64
	}{
		{"d/", observation.KindObjectAndPrefix, 2, 5},
		{"e/", observation.KindObject, 0, 0},
		{"gone/", observation.KindAbsent, 0, 0},
	} {
		t.Run(test.path, func(t *testing.T) {
			got, err := refreshFakeAzure(t, server.URL, test.path)
			if err != nil || got.Kind != test.kind {
				t.Fatalf("refresh = %+v, %v, want %s", got, err, test.kind)
			}
			if test.objects != 0 && (got.Stats == nil || got.Stats.Count != test.objects || got.Stats.Bytes != test.bytes) {
				t.Errorf("subtree = %+v, want %d objects of %d bytes", got.Stats, test.objects, test.bytes)
			}
		})
	}
}

// refreshFakeAzure refreshes the key prefix path of az://acct/cont at
// endpoint through the live source Varve opens.
func refreshFakeAzure(t *testing.T, endpoint, path string) (observation.Result, error) {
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
	results, err := observation.ObserveMany(ctx, observer, observation.Target{Path: path}, []string{path}, limits)
	if err != nil || len(results) != 1 {
		return observation.Result{}, err
	}
	return results[0].Result, nil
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

// TestAWalkOfAnUpgradedAccountIsNotWritten walks d/ for a version of a
// listing of the account while it was flat that does not say so: a walk of the
// account upgraded to a hierarchical namespace answers its figures and is not
// written into the listing, and one of the account as it was is.
func TestAWalkOfAnUpgradedAccountIsNotWritten(t *testing.T) {
	flat := httptest.NewServer(swathtest.FakeAzureAccount{Listings: new(atomic.Int32)})
	defer flat.Close()
	upgraded := httptest.NewServer(swathtest.FakeAzureAccount{Hierarchical: true, Listings: new(atomic.Int32)})
	defer upgraded.Close()

	listed, err := swathlist.BucketListing(storage.BucketRefreshBinding{Provider: storage.BucketProviderAzure, Namespace: "acct", Name: "cont"}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	listed.Connection.Endpoint = flat.URL
	listed.Output, listed.Report = filepath.Join(t.TempDir(), "listing"), filepath.Join(t.TempDir(), "report.json")
	if exit := swathlist.RunListing(t.Context(), listed, io.Discard, io.Discard); exit != 0 {
		t.Fatalf("list the container: exit %d", exit)
	}
	swathtest.EditManifest(t, listed.Output, func(manifest map[string]any) {
		delete(swathtest.Extension(manifest)["source"].(map[string]any), "namespace")
	})
	manifest, err := os.ReadFile(filepath.Join(listed.Output, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name     string
		endpoint string
		entries  int64
		want     error
	}{
		{"as it was", flat.URL, 1, nil},
		{"upgraded", upgraded.URL, 2, refresh.ErrIncompatibleDataset},
	} {
		t.Run(test.name, func(t *testing.T) {
			live, err := source.Open(t.Context(), listed.Source, source.Options{Endpoint: test.endpoint, Anonymous: true})
			if err != nil {
				t.Fatal(err)
			}
			defer live.Close()

			prepare := &rangePrepare{location: listed.Output, base: fmt.Sprintf("%x", sha256.Sum256(manifest)), manifest: manifest, unlock: func() {}}
			summary, err := prepare.walkObjects(t.Context(), live, listing.WalkRequest{Prefix: []byte("d/")}, func(listing.WalkBatch) error { return nil })
			if err != nil || summary.Entries != test.entries {
				t.Fatalf("walk = %+v, %v, want %d entries", summary, err, test.entries)
			}
			if _, err := prepare.version(); !errors.Is(err, test.want) {
				t.Errorf("version = %v, want %v", err, test.want)
			}
		})
	}
}
