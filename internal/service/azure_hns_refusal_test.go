// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
)

// TestAzureHierarchicalNamespaceRefused points swath, as Varve sets it up,
// at a fake Azure Blob service whose storage account has a hierarchical
// namespace, or will not say which it has (Get Account Information is
// refused): an inventory of the container ends failed, not_listable, with
// no output, and a live refresh of a key prefix, through the source Varve
// opens, is storage.ErrNotListable. Neither the listing nor the walk sends
// a List Blobs request; the refresh's reachability probe is answered by the
// test (walkOnly), so the count is the walk's.
func TestAzureHierarchicalNamespaceRefused(t *testing.T) {
	for _, account := range []struct {
		name string
		fake fakeAzureAccount
	}{
		{"hierarchical", fakeAzureAccount{hierarchical: true, listings: new(atomic.Int32)}},
		{"untold", fakeAzureAccount{refuseInformation: true, listings: new(atomic.Int32)}},
		{"untold, multiline", fakeAzureAccount{refuseInformation: true, informationMessage: "This request is not authorized.\nRequestId:fake\nTime:2024-01-01T00:00:00Z", listings: new(atomic.Int32)}},
	} {
		t.Run(account.name, func(t *testing.T) {
			server := httptest.NewServer(account.fake)
			defer server.Close()

			if outcome := listFakeAzure(t, server.URL); *outcome != (storage.ListingOutcome{Failed: true, Reason: "not_listable"}) {
				t.Errorf("inventory outcome = %+v, want failed, not_listable", *outcome)
			}
			if err := refreshFakeAzure(t, server.URL); !errors.Is(err, storage.ErrNotListable) {
				t.Errorf("live refresh of d/ = %v, want storage.ErrNotListable", err)
			}
			if listings := account.fake.listings.Load(); listings != 0 {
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
			fake := fakeAzureAccount{refuseListing: refusal.message, refuseStatus: refusal.status, listings: new(atomic.Int32)}
			server := httptest.NewServer(fake)
			defer server.Close()

			err := refreshFakeAzure(t, server.URL)
			if err == nil || errors.Is(err, storage.ErrNotListable) {
				t.Errorf("live refresh of d/ = %v, want the provider's error, not storage.ErrNotListable", err)
			}
			if fake.listings.Load() == 0 {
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
	location, options := swathsource.AzureSource("acct", "cont")
	options.Endpoint, options.Anonymous = endpoint, true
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

// listFakeAzure runs Varve's inventory listing of az://acct/cont against
// endpoint and returns the outcome Varve reads from swath's report. It
// fails the test if the listing wrote any output.
func listFakeAzure(t *testing.T, endpoint string) *storage.ListingOutcome {
	t.Helper()
	dir := t.TempDir()
	listing := swathlist.AzureListing("acct", "cont", true)
	listing.EndpointURL = endpoint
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

// fakeAzureAccount answers Get Account Information and List Blobs for a
// container holding a.txt and d/b.txt, whose blobs carry a resource type
// as a hierarchical namespace's do, and counts the List Blobs requests in
// listings. Get Account Information is refused 403, with the message
// informationMessage when it is set, when refuseInformation is. A List
// Blobs request is answered refuseStatus (400 when unset) with the message
// refuseListing when it is set.
type fakeAzureAccount struct {
	hierarchical       bool
	refuseInformation  bool
	informationMessage string
	refuseListing      string
	refuseStatus       int
	listings           *atomic.Int32
}

const fakeAzureError = `<?xml version="1.0" encoding="utf-8"?>` +
	`<Error><Code>%s</Code><Message>%s</Message></Error>`

const fakeAzureBlob = `<Blob><Name>%s</Name><Properties>` +
	`<Last-Modified>Mon, 01 Jan 2024 00:00:00 GMT</Last-Modified><Etag>0x8D0000000000001</Etag>` +
	`<Content-Length>%d</Content-Length><BlobType>BlockBlob</BlobType><ResourceType>file</ResourceType>` +
	`</Properties></Blob>`

func (account fakeAzureAccount) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	w.Header().Set("x-ms-version", "2025-01-05")
	w.Header().Set("x-ms-request-id", "fake")

	switch {
	case query.Get("restype") == "account" && account.refuseInformation:
		w.Header().Set("x-ms-error-code", "AuthorizationFailure")
		if account.informationMessage == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(w, fakeAzureError, "AuthorizationFailure", account.informationMessage)
	case query.Get("restype") == "account":
		w.Header().Set("x-ms-sku-name", "Standard_LRS")
		w.Header().Set("x-ms-account-kind", "StorageV2")
		w.Header().Set("x-ms-is-hns-enabled", fmt.Sprint(account.hierarchical))
		w.WriteHeader(http.StatusOK)
	case query.Get("restype") == "container" && query.Get("comp") == "list" && account.refuseListing != "":
		account.listings.Add(1)
		status, code := http.StatusBadRequest, "InvalidQueryParameterValue"
		if account.refuseStatus != 0 {
			status, code = account.refuseStatus, http.StatusText(account.refuseStatus)
		}
		w.Header().Set("x-ms-error-code", code)
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		fmt.Fprintf(w, fakeAzureError, code, account.refuseListing)
	case query.Get("restype") == "container" && query.Get("comp") == "list":
		account.listings.Add(1)
		var body strings.Builder
		body.WriteString(`<?xml version="1.0" encoding="utf-8"?><EnumerationResults ContainerName="cont"><Blobs>`)
		switch prefix := query.Get("prefix"); {
		case query.Get("delimiter") == "" && prefix == "":
			fmt.Fprintf(&body, fakeAzureBlob, "a.txt", 3)
			fmt.Fprintf(&body, fakeAzureBlob, "d/b.txt", 5)
		case prefix == "":
			fmt.Fprintf(&body, fakeAzureBlob, "a.txt", 3)
			body.WriteString(`<BlobPrefix><Name>d/</Name></BlobPrefix>`)
		case strings.HasPrefix(prefix, "d/"):
			fmt.Fprintf(&body, fakeAzureBlob, "d/b.txt", 5)
		}
		body.WriteString(`</Blobs><NextMarker/></EnumerationResults>`)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, body.String())
	default:
		w.Header().Set("x-ms-error-code", "UnsupportedQueryParameter")
		w.WriteHeader(http.StatusBadRequest)
	}
}
