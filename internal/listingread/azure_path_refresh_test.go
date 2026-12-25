// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// TestRefreshAnAzurePathAnonymously reads a path of an Azure container
// live with anonymous true, with credentials in the server's environment:
// the lister is opened without credentials, an exact key is read as any
// other, and a prefix whose namespace swath cannot establish without
// credentials is STORAGE_NOT_LISTABLE.
func TestRefreshAnAzurePathAnonymously(t *testing.T) {
	t.Setenv("AZURE_STORAGE_KEY", swathtest.AzureSecret)
	t.Setenv("AZURE_STORAGE_SAS_TOKEN", "sv=2026-01-01&sig="+swathtest.AzureSecret)
	record := openAzurePathRefreshRecord(t)

	size := int64(5)
	walk := &walkLister{lookup: listing.LookupResult{State: listing.LookupPresent, Entry: &listing.Entry{Key: []byte("public.jpg"), Kind: listing.KindObject, Size: &size}}}
	var anonymous []bool
	record.resolver.openLive = func(_ context.Context, _ storage.BucketRecord, withoutCredentials bool) (swathsource.Lister, error) {
		anonymous = append(anonymous, withoutCredentials)
		return walk, nil
	}
	serve := wiredServer(t, record.backend())

	status, created := serve(http.MethodPost, "/api/v1/storage", `{"slug": "media", "kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "images"}, "live_listing": true}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, created)
	}
	for _, path := range []string{"public.jpg", "shots/"} {
		if status, registered := serve(http.MethodPost, "/api/v1/storage/media/paths", `{"path": "`+path+`"}`); status != http.StatusCreated {
			t.Fatalf("registerPath %s = %d %v", path, status, registered)
		}
	}

	anonymous = nil
	status, refreshed := serve(http.MethodPost, "/api/v1/storage/media/path/refresh?path=public.jpg", `{"anonymous": true}`)
	if status != http.StatusOK || swathtest.At(refreshed, "registration.observation.entry.size_bytes") != 5.0 {
		t.Fatalf("refreshPath of a public key, anonymous = %d %v", status, refreshed)
	}
	if len(anonymous) != 1 || !anonymous[0] {
		t.Fatalf("the exact key's lister was opened anonymous %v, want [true]", anonymous)
	}

	anonymous = nil
	walk.walkErr = refusedFor(listing.ErrNotFlat, fmt.Errorf("%w: Azure Blob: account mediastore: cannot establish that its namespace is flat (403); only flat accounts are listed (--azure-assume-flat asserts it)", listing.ErrUnsupported))
	status, answer := serve(http.MethodPost, "/api/v1/storage/media/path/refresh?path=shots/", `{"anonymous": true}`)
	if status != http.StatusConflict || swathtest.At(answer, "error.code") != "STORAGE_NOT_LISTABLE" {
		t.Fatalf("refreshPath of a prefix, anonymous = %d %v, want STORAGE_NOT_LISTABLE", status, answer)
	}
	if len(anonymous) != 1 || !anonymous[0] {
		t.Fatalf("the prefix's lister was opened anonymous %v, want [true]", anonymous)
	}
}

// TestAnAzureDirectoryIsNoObjectAtItsKey reads an exact key that names a
// directory of a hierarchical namespace, which swath's lookup answers
// present as the key plus "/", a prefix: a registration's first
// observation and a refresh both find no object at the key, absent with
// no object's facts.
func TestAnAzureDirectoryIsNoObjectAtItsKey(t *testing.T) {
	record := openAzurePathRefreshRecord(t)
	walk := &walkLister{lookup: listing.LookupResult{State: listing.LookupPresent, Entry: &listing.Entry{Key: []byte("shots/"), Kind: listing.KindPrefix}}}
	record.resolver.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return walk, nil
	}
	serve := wiredServer(t, record.backend())

	status, created := serve(http.MethodPost, "/api/v1/storage", `{"slug": "media", "kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "images"}, "live_listing": true}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, created)
	}
	status, registered := serve(http.MethodPost, "/api/v1/storage/media/paths", `{"path": "shots"}`)
	if status != http.StatusCreated || swathtest.At(registered, "registration.observation.kind") != "absent" || swathtest.At(registered, "registration.observation.entry") != nil {
		t.Fatalf("registerPath of a directory's key = %d %v, want absent with no object", status, registered)
	}
	status, refreshed := serve(http.MethodPost, "/api/v1/storage/media/path/refresh?path=shots", `{}`)
	if status != http.StatusOK || swathtest.At(refreshed, "registration.observation.kind") != "absent" || swathtest.At(refreshed, "registration.observation.entry") != nil {
		t.Fatalf("refreshPath of a directory's key = %d %v, want absent with no object", status, refreshed)
	}
}

// TestAnAzureLiveReadAnswersWhatSwathTells answers a live read of an Azure
// container by what swath's lister tells of its failure: credentials its
// constructor refuses (a SAS naming a parameter swath sets itself) and a
// refusal of the provider are STORAGE_UNREACHABLE access_denied, an
// ordinary provider failure of no class of its own UNAVAILABLE; only the
// namespace and level-order refusals (TestAzureContainerReadLive) are
// STORAGE_NOT_LISTABLE.
func TestAnAzureLiveReadAnswersWhatSwathTells(t *testing.T) {
	record := openAzurePathRefreshRecord(t)

	var openErr, readErr error
	walk := &walkLister{}
	record.resolver.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		if openErr != nil {
			return nil, openErr
		}
		walk.walkErr = readErr
		return walk, nil
	}
	record.reads.setOpenLive(func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		if openErr != nil {
			return nil, openErr
		}
		return swathtest.PageLister{Answer: func(listing.PageRequest) (listing.Page, error) { return listing.Page{}, readErr }}, nil
	})
	serve := wiredServer(t, record.backend())

	status, created := serve(http.MethodPost, "/api/v1/storage", `{"slug": "media", "kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "images"}, "live_listing": true}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, created)
	}
	if status, registered := serve(http.MethodPost, "/api/v1/storage/media/paths", `{"path": "shots/"}`); status != http.StatusCreated {
		t.Fatalf("registerPath = %d %v", status, registered)
	}

	for _, test := range []struct {
		name   string
		open   error
		read   error
		status int
		code   string
		reason any
	}{
		{name: "a SAS the constructor refuses", open: fmt.Errorf("%w: the shared access signature names comp, a request parameter swath sets itself", listing.ErrUnsupported), status: http.StatusConflict, code: "STORAGE_UNREACHABLE", reason: "access_denied"},
		{name: "expired credentials", read: fmt.Errorf("%w: 403 AuthenticationFailed", listing.ErrAuth), status: http.StatusConflict, code: "STORAGE_UNREACHABLE", reason: "access_denied"},
		{name: "an ordinary provider 4xx", read: fmt.Errorf("%w: 400 InvalidQueryParameterValue", listing.ErrUnsupported), status: http.StatusServiceUnavailable, code: "UNAVAILABLE", reason: nil},
	} {
		openErr, readErr = test.open, test.read
		for name, request := range map[string][2]string{
			"listEntries": {http.MethodGet, "/api/v1/storage/media/entries?source=live&path=shots/"},
			"refreshPath": {http.MethodPost, "/api/v1/storage/media/path/refresh?path=shots/"},
		} {
			body := ""
			if request[0] == http.MethodPost {
				body = `{}`
			}
			status, answer := serve(request[0], request[1], body)
			if status != test.status || swathtest.At(answer, "error.code") != test.code || swathtest.At(answer, "error.details.reason") != test.reason {
				t.Errorf("%s of %s = %d %v, want %d %s %v", name, test.name, status, answer, test.status, test.code, test.reason)
			}
		}
	}
}

func openAzurePathRefreshRecord(t *testing.T) composition {
	t.Helper()

	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(t.Context(), home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return compose(store, home, "test", nil)
}
