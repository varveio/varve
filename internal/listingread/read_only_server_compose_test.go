// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/sqlite"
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
	reads := listingread.New(store, listingread.Options{RecordHome: string(home), LocalOnly: true})
	defer func() { _ = reads.Close() }()
	handle, attached, err := listingread.GetBrowserHandleForTest(ctx, reads, id)
	if err != nil || !attached {
		t.Fatalf("handle = %t, %v", attached, err)
	}

	wantInvID := extid.NewInventoryID(*handle.InventoryID).String()
	refused := func(when string) {
		t.Helper()
		before := remote.RequestCount()
		for _, err := range listingread.RecheckRemoteReadOnlyForTest(ctx, reads, id, handle, "fixture-bucket") {
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeReadOnly || refusal.Details()["reason"] != "remote_inventory" ||
				refusal.Details()["storage_id"] != id.String() || refusal.Details()["inventory_id"] != wantInvID {
				t.Errorf("%s: %v (details=%v), want READ_ONLY remote_inventory with storage_id=%s inventory_id=%s", when, err, refusal.Details(), id.String(), wantInvID)
			}
		}
		if requests := remote.RequestCount() - before; requests != 0 {
			t.Errorf("%s: the store was asked %d requests, want none", when, requests)
		}
	}
	refused("nothing open")

	listingread.LimitsForTest(reads).SetLocalOnly(false)
	if err := listingread.AcquireAndReleaseBucketForTest(ctx, reads, id, handle, "fixture-bucket"); err != nil {
		t.Fatal(err)
	}
	listingread.LimitsForTest(reads).SetLocalOnly(true)
	refused("the inventory open")
}
