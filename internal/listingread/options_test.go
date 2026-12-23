// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// TestOneOpenerReachesEveryLiveRead builds the reads with an opener of a
// Bucket's live lister that refuses (Options.OpenLive), and reads a Bucket
// live through the server: browsing, a live usage report and a refresh
// (Reads.Resolver). Each asks that opener, and nothing reaches the Bucket's
// provider.
func TestOneOpenerReachesEveryLiveRead(t *testing.T) {
	var provider atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		provider.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(endpoint.Close)

	var asked atomic.Int32
	refuse := func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		asked.Add(1)
		return nil, errors.New("this composition opens no provider")
	}
	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(t.Context(), home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	record := composeOver(store, store, thisMachine(), localfs.NewSource("test"), home, "test", Options{OpenLive: refuse})
	t.Cleanup(func() { _ = record.close() })
	serve := wiredServer(t, record.backend())

	body := `{"slug": "lake", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-lake", "region": "us-east-1", "endpoint_url": "` + endpoint.URL + `", "path_style": true}, "anonymous": true, "live_listing": true}`
	if status, added := serve(http.MethodPost, "/api/v1/storage", body); status != http.StatusCreated {
		t.Fatalf("add lake: %d %v", status, added)
	}
	for _, read := range []struct{ name, method, route, body string }{
		{"browsing", http.MethodGet, "/api/v1/storage/lake/entries?source=live", ""},
		{"a live usage report", http.MethodGet, "/api/v1/storage/lake/usage?source=live", ""},
		{"a refresh", http.MethodPost, "/api/v1/storage/lake/paths", `{"path": "a/"}`},
	} {
		before := asked.Load()
		status, answer := serve(read.method, read.route, read.body)
		if asked.Load() == before {
			t.Errorf("%s = %d %v, and it did not ask the reads' opener", read.name, status, answer)
		}
	}
	if got := provider.Load(); got != 0 {
		t.Fatalf("the provider was asked %d times, want none", got)
	}
}

// TestLocalOnlyReadsNoRemoteInventory builds the reads LocalOnly and asks
// each path that reads an inventory, other than browsing
// (TestAReadOnlyBrowserAsksNoObjectStore), for one kept in an object
// store: the Resolver's inventory metadata, a named listing, and an
// import (Importer). Each is refused READ_ONLY, and no connection reaches
// the store.
func TestLocalOnlyReadsNoRemoteInventory(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(t.Context(), home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	reads := New(store, Options{RecordHome: string(home), LocalOnly: true})
	t.Cleanup(func() { _ = reads.Close() })

	ctx := t.Context()
	handle := storage.InventoryHandleRecord{Location: "s3://datasets/run/", Snapshot: []byte("pins"), ManifestSHA256: strings.Repeat("0", 64)}
	bucket, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Name: "fixture-bucket", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false)})
	if err != nil {
		t.Fatal(err)
	}
	filesystem, err := storage.NewFilesystemRefreshBinding(locatorOf(t))
	if err != nil {
		t.Fatal(err)
	}
	filesystemID := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{3}}}

	resolver := reads.Resolver("test")
	publication := resolver.(storage.ListingPublication)
	named := resolver.(storage.NamedListingResolver)
	for name, read := range map[string]func() error{
		"publication time": func() error { _, err := publication.ListingPublishedAt(ctx, handle); return err },
		"space":            func() error { _, err := publication.ListingSpace(ctx, handle); return err },
		"named listing": func() error {
			_, err := named.ResolveNamedListing(ctx, filesystemID, filesystem, handle)
			return err
		},
		"import": func() error { _, err := reads.Importer().ReadListing(ctx, handle.Location, bucket); return err },
	} {
		err := read()
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeReadOnly {
			t.Errorf("%s = %v, want READ_ONLY", name, err)
		}
	}
	if got := remote.ConnectionCount(); got != 0 {
		t.Fatalf("%d connections reached the object store, want none", got)
	}
}

// locatorOf is the locator of a new temporary disk.
func locatorOf(t *testing.T) string {
	t.Helper()
	locator := testtemp.NewDisk(t).Address
	return locator.String()
}
