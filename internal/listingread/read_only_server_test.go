// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// newRemoteRecord records, in a home of its own, a Bucket whose inventory
// in use is kept in the fake object store at s3://datasets/run/, with a/
// and deep/ registered and its figures counted, and closes the record: the
// home, the Bucket and the store.
func newRemoteRecord(t *testing.T) (Home, extid.StorageID, *swathtest.FakeS3) {
	t.Helper()
	ctx := t.Context()
	// A CA bundle in the environment makes the AWS SDK refuse the fake
	// store's client before it sends anything.
	t.Setenv("AWS_CA_BUNDLE", "")
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	home := Home(t.TempDir())
	backend, closeRecord, err := openBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	opened := v1Over(t, backend, home)
	created := opened.SwathTestBucket(t, "fixture-bucket")
	for _, path := range []string{"a/", "deep/"} {
		if _, err := opened.Register(ctx, created.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
	id := swathtest.StorageIDOf(t, created)
	seedGroupInventory(t, backend, id, "s3://datasets/run/")
	if err := closeRecord(); err != nil {
		t.Fatal(err)
	}
	return home, id, remote
}

// TestAReadOnlyBrowserAsksNoObjectStore asks the inventory browser of reads
// that read only local inventories (Options.LocalOnly), as a read-only
// server's do, for a Bucket's inventory kept in an object store:
// acquiring it, rechecking it, and rechecking the listing a level cached
// from it, each refused READ_ONLY with the store asked nothing. With the
// inventory already open, as a browser that reads it would hold it, each
// is refused so too, before the store is asked whether it is still there.
func TestAReadOnlyBrowserAsksNoObjectStore(t *testing.T) {
	ctx := t.Context()
	home, id, remote := newRemoteRecord(t)
	store, _, err := sqlite.OpenReadOnly(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	reads := New(store, Options{RecordHome: string(home), LocalOnly: true})
	defer func() { _ = reads.Close() }()
	browser := reads.listingSource.inventories
	handle, attached, err := browser.handle(ctx, id)
	if err != nil || !attached {
		t.Fatalf("handle = %t, %v", attached, err)
	}
	source := bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket")

	refused := func(when string) {
		t.Helper()
		before := remote.RequestCount()
		_, acquireErr := browser.acquire(ctx, source, id, handle)
		for _, err := range []error{acquireErr, browser.recheck(ctx, id, handle), reads.CheckInventoryListing(ctx, id, handle)} {
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeReadOnly || refusal.Details()["reason"] != "remote_inventory" {
				t.Errorf("%s: %v, want READ_ONLY for the reason remote_inventory", when, err)
			}
		}
		if requests := remote.RequestCount() - before; requests != 0 {
			t.Errorf("%s: the store was asked %d requests, want none", when, requests)
		}
	}
	refused("nothing open")

	reads.settings().localOnly = false
	lease, err := browser.acquire(ctx, source, id, handle)
	if err != nil {
		t.Fatal(err)
	}
	lease.release()
	reads.settings().localOnly = true
	refused("the inventory open")
}

// TestUnsupportedFeatureNamesNothingOfTheStore reports a feature the reader
// does not read, found under an error that quotes the store's request: the
// answer names the feature and the part, and nothing of the request.
func TestUnsupportedFeatureNamesNothingOfTheStore(t *testing.T) {
	cause := fmt.Errorf("GET https://datasets.s3.amazonaws.com/run/data/part-00000.parquet?X-Amz-Signature=abc for 123456789012: %w",
		&seekparquet.UnsupportedError{Code: "unsupported_encoding", Detail: "codec LZO in part data/part-00000.parquet"})
	unsupported, ok := unsupportedFeature(cause)
	if !ok {
		t.Fatal("the feature was not found")
	}
	message := unsupportedInventoryHandle(unsupported).Error()
	if !strings.Contains(message, "codec LZO") {
		t.Errorf("message = %q, want the feature named", message)
	}
	for _, secret := range []string{"datasets", "amazonaws", "X-Amz", "123456789012", "https://"} {
		if strings.Contains(message, secret) {
			t.Errorf("message says %q: %s", secret, message)
		}
	}
}
