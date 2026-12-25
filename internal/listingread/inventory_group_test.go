// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// seedGroupInventory records the listing at location for selected and
// puts it in use, and for a Bucket counts its stored totals.
func seedGroupInventory(t *testing.T, backend server.Backend, selected extid.StorageID, location string) {
	t.Helper()
	store := swathtest.RecordStore(t, backend)
	swathtest.SeedGroupInventory(t, backend, selected, location, listingread.CheckInventoryForTest, func(ctx context.Context, binding storage.RefreshBinding, loc string) (storage.ImportedListing, error) {
		reads := listingread.New(store, listingread.Options{})
		defer func() { _ = reads.Close() }()
		if listingread.RemoteLocation(loc) {
			return reads.Importer().ReadListing(ctx, loc, binding, anyManifest)
		}
		return reads.ReadReceived(ctx, folderAt(loc), binding, anyManifest)
	})
}
