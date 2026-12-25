// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// errListing is what a listing answers once the lister has admitted it.
var errListing = errors.New("the Bucket is being listed")

// admittedRunner starts no listing: taking a new inventory's folder, which
// follows every check of a create, is errListing.
type admittedRunner struct {
	storage.ListingRunner
}

func (admittedRunner) Hold(extid.StorageID, extid.Payload) (storage.ListingProcess, error) {
	return nil, errListing
}

func (admittedRunner) Reopen(extid.StorageID, extid.Payload) (storage.ListingProcess, error) {
	return reopenedFolder{}, nil
}

// reopenedFolder is the folder of an interrupted inventory.
type reopenedFolder struct {
	storage.ListingProcess
}

func (reopenedFolder) Checkpointed() bool { return true }

func (reopenedFolder) Release() error { return nil }

// interruptedStore holds one interrupted inventory of the Bucket. Its
// resume, whose write follows every check, is errListing.
type interruptedStore struct {
	*storesqlite.Store
	record storage.InventoryRecord
}

func (store interruptedStore) GetInventoryRecord(context.Context, extid.Payload) (storage.InventoryRecord, error) {
	return store.record, nil
}

func (interruptedStore) ResumeListing(context.Context, storage.ListingResume) (storage.InventoryRecord, bool, error) {
	return storage.InventoryRecord{}, false, errListing
}

// TestServerRefusesToReadABucketItsClientsRead asks a server to refresh a
// path of a Bucket, to list it and to resume a listing of it. A server
// whose clients run elsewhere refuses each for a Bucket whose reader is
// client, as INVALID_REQUEST with the reason client_reader
// (api/v1/spec/api/schemas/Storage.md#reader). Live listing off is checked
// after it. It reads one whose reader is server, and so
// does a server in the client's own process either.
func TestServerRefusesToReadABucketItsClientsRead(t *testing.T) {
	attempt := int64(1)
	for _, test := range []struct {
		name        string
		reader      storage.BucketReader
		clientsRead bool
		liveListing bool
		refused     bool
	}{
		{"reader client", storage.ReaderClient, true, true, true},
		{"reader client, live listing off", storage.ReaderClient, true, false, true},
		{"reader server", storage.ReaderServer, true, true, false},
		{"reader client, in the client's process", storage.ReaderClient, false, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := &truncatingSource{}
			bucket := newRegistrationBucket(t, test.liveListing, source, "runs/")
			if _, err := bucket.service.UpdateStorage(t.Context(), storage.StorageRef{ID: &bucket.id}, storage.StorageUpdate{Reader: &test.reader}); err != nil {
				t.Fatal(err)
			}
			bucket.service.SetPlacement(storage.Placement{ClientsRead: test.clientsRead})
			interrupted := interruptedStore{Store: bucket.store, record: storage.InventoryRecord{
				ID: extid.Payload{7}, StorageID: bucket.id, Status: storage.InventoryInterrupted, Ownership: storage.InventoryManaged, Attempt: &attempt,
			}}
			lister := storage.NewInventoryLister(interrupted, bucket.service, nil, admittedRunner{}, storage.OwnHome{}, false)
			defer func() { _ = lister.Close(context.Background()) }()

			refused := map[string]any{"field": "storage", "reason": "client_reader", "storage_id": bucket.id.String()}
			live := storage.EntrySourceLive
			_, refreshed := bucket.refresher.RefreshPath(t.Context(), bucket.id, "runs/", storage.PathRefreshRequest{Source: &live})
			_, _, created := lister.Create(t.Context(), bucket.id, storage.InventoryCreateRequest{})
			_, resumed := lister.Resume(t.Context(), interrupted.record.ID)
			for _, read := range []struct {
				name     string
				err      error
				admitted error
			}{
				{"refreshPath", refreshed, nil},
				{"createInventory", created, errListing},
				{"resumeInventory", resumed, errListing},
			} {
				var refusal *apierr.Error
				switch {
				case !test.refused:
					if !errors.Is(read.err, read.admitted) {
						t.Errorf("%s = %v, want the Bucket read", read.name, read.err)
					}
				case !errors.As(read.err, &refusal) || refusal.Code() != apierr.CodeInvalidRequest || !maps.Equal(refusal.Details(), refused):
					t.Errorf("%s = %v, want INVALID_REQUEST with %v", read.name, read.err, refused)
				}
			}
			if read := len(source.paths) != 0; read == test.refused {
				t.Errorf("the refresh read the Bucket: %t, want %t", read, !test.refused)
			}
		})
	}
}
