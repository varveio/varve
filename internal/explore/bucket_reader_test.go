// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// presentObject is a Bucket reader in which every key is an object, and
// counts the keys it looks up.
type presentObject struct {
	explore.InventoryReader
	lookups int
}

func (reader *presentObject) BucketObjectPresent(context.Context, extid.StorageID, storage.BucketRecord, string, *storage.InventoryHandleRecord, bool) (bool, error) {
	reader.lookups++
	return true, nil
}

// TestLiveReadsOfABucketItsClientsRead covers the two live reads of a
// Bucket that name it otherwise than by a folder of a recorded storage: by
// the URI of a public Bucket, and by the key of an object, whose refusal
// looks the key up only to say more. A server whose clients read the
// Bucket makes neither; one in the client's own process makes both.
func TestLiveReadsOfABucketItsClientsRead(t *testing.T) {
	for _, test := range []struct {
		name        string
		clientsRead bool
		lookups     int
	}{
		{"served to clients", true, 0},
		{"in the client's process", false, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := openTestStore(t.Context(), t, filepath.Join(t.TempDir(), "varve.db"))
			writer := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
			writer.SetPlacement(storage.Placement{ClientsRead: test.clientsRead})
			id := addTestBucket(t, writer, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Options: map[string]string{"region": "us-east-1"}, Reader: new(storage.ReaderClient)})
			objects := &presentObject{}
			service := teststorage.NewExplore(store, explore.Readers{Buckets: objects, Placement: writer.Placement}, nil)

			_, err := service.ResolvePublicBucket(t.Context(), "s3://archive/logs/", nil)
			var refusal *apierr.Error
			refused := errors.As(err, &refusal) && refusal.Code() == apierr.CodeInvalidRequest && refusal.Details()["field"] == "storage"
			if refused != test.clientsRead || !refused && err != nil {
				t.Errorf("the public Bucket s3://archive = %v, want INVALID_REQUEST naming the storage: %t", err, test.clientsRead)
			}

			_, err = service.ListEntries(t.Context(), id, "logs/a", explore.EntriesRequest{Source: new(storage.EntrySourceLive), Limit: 10})
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidPath || objects.lookups != test.lookups {
				t.Errorf("entries of the object logs/a = %v with %d lookups, want INVALID_PATH with %d", err, objects.lookups, test.lookups)
			}
		})
	}
}
