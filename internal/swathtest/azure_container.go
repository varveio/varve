// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// AddAzureContainer adds the Azure container name in storageAccount, with
// live listing off and the slug storageAccount-name, to the record at
// databasePath through the storage service, and returns its ID.
func AddAzureContainer(t *testing.T, databasePath, storageAccount, name string) extid.StorageID {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.Open(ctx, databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	slug := storageAccount + "-" + name
	service := teststorage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	resource, _, err := service.AddBucket(ctx, storage.NewBucket{Provider: storage.BucketProviderAzure, Name: name, Slug: &slug, StorageAccount: storageAccount, LiveListing: new(false)})
	if err != nil {
		t.Fatal(err)
	}
	return resource.ID()
}
