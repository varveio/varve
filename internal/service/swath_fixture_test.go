// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// checkInventory prepares the handle of the whole-storage listing at
// location, of the storage binding names, without putting an inventory in
// use: a commit reads it (listingread.Reads), and the refresher's
// resolver dates it and reads a Filesystem listing's disk space, as they do
// when an inventory is put in use. A listing the import refuses, or one of
// another storage or of part of one, is an error.
func checkInventory(ctx context.Context, binding storage.RefreshBinding, location string) (storage.InventoryHandleRecord, error) {
	reads := listingread.New(nil, listingread.Options{})
	defer func() { _ = reads.Close() }()
	listing, err := readListing(ctx, reads, binding, location)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	if !listing.OfStorage || !listing.Whole {
		return storage.InventoryHandleRecord{}, fmt.Errorf("the listing at %s is not of the whole storage", location)
	}

	handle := storage.InventoryHandleRecord{Location: location, ManifestSHA256: listing.ManifestSHA256, Snapshot: listing.Snapshot}
	publication := reads.Resolver("test").(storage.ListingPublication)
	if handle.PublishedAt, err = publication.ListingPublishedAt(ctx, handle); err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	handle.Space, err = publication.ListingSpace(ctx, handle)
	return handle, err
}

// readListing reads the listing at location, a folder or an address in an
// object store, as a commit of it does.
func readListing(ctx context.Context, reads listingread.Reads, binding storage.RefreshBinding, location string) (storage.ImportedListing, error) {
	if listingread.RemoteLocation(location) {
		return reads.Importer().ReadListing(ctx, location, binding, anyManifest)
	}
	return reads.ReadReceived(ctx, func() (*os.Root, error) { return os.OpenRoot(location) }, binding, anyManifest)
}

// attachBucketHandle records the dataset at location as an external
// inventory and puts it in use on id, returning the stored handle.
func attachBucketHandle(ctx context.Context, databasePath string, id extid.StorageID, location string) (storage.InventoryHandleRecord, error) {
	store, err := sqlite.Open(ctx, databasePath)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	defer func() { _ = store.Close() }()

	binding, err := store.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	handle, err := checkInventory(ctx, binding, location)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}
	return swathtest.RecordInUse(ctx, store, id, handle)
}

// v1Record is a record served through the handler the command line
// builds (NewAPIHandler over OpenBackend), with the v1 client over it, the
// backend behind it, the record's store, for writes the API does not make,
// and its home.
type v1Record struct {
	*swathtest.Record
	backend server.Backend
	store   *sqlite.Store
	home    Home
}

// openV1Record opens a new record in a temporary home.
func openV1Record(t *testing.T) *v1Record {
	t.Helper()
	return openV1RecordAt(t, Home(t.TempDir()))
}

// openV1RecordAt opens the record of home, creating it when it has none,
// with teststorage's cursor secret, so that a test may serve its Service
// beside an Explore of teststorage's. The record closes when the test ends.
func openV1RecordAt(t *testing.T, home Home) *v1Record {
	t.Helper()
	_, backend, closeRecord, err := openComposition(context.Background(), home, "test", teststorage.CursorSecret())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	backend.Service.SetPlacement(ownClient)
	return v1Over(t, backend, home)
}

// v1Over is the v1 record over a backend the caller opened and closes.
func v1Over(t *testing.T, backend server.Backend, home Home) *v1Record {
	t.Helper()
	client, err := apiclient.Local(responsecheck.Handler(t, NewAPIHandler(backend)))
	if err != nil {
		t.Fatal(err)
	}
	return &v1Record{Record: &swathtest.Record{Client: client}, backend: backend, store: swathtest.RecordStore(t, backend), home: home}
}

// decodeError is the failure that data, the body of an answer with status,
// reports, and the zero one when it reports none.
func decodeError(t *testing.T, status int, data []byte) apiv1.ErrorBody {
	t.Helper()
	var envelope apiv1.Error
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatalf("answer %d %s is no error: %v", status, data, err)
	}
	return envelope.Error
}

// gcsTestBucket adds "fixture-gcs", the Cloud Storage bucket swathtest.GCSObjects
// lists, with live listing as live says. The v1 API imports its listing
// where it imports no S3 listing (listsStorage); with live listing off,
// registering a path the inventory lacks reads nothing live.
func (record *v1Record) gcsTestBucket(t *testing.T, live bool) apiv1.Storage {
	t.Helper()
	created, err := record.AddStorage(context.Background(), apiv1.CreateStorageRequest{
		Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: swathtest.NewStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"}),
		LiveListing: new(live),
	})
	if err != nil {
		t.Fatal(err)
	}
	return created.Storage
}

func patchStorageSettings(value any) *apiv1.StorageSettingsPatch {
	settings := new(apiv1.StorageSettingsPatch)
	swathtest.EncodeFixtureSettings(value, settings)
	return settings
}

// anyManifest is a check that takes every manifest, for a test of what the
// parts and their rows show.
func anyManifest(storage.ImportedListing) error { return nil }
