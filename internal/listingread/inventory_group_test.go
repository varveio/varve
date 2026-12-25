// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// seedGroupInventory records the listing at location for selected and
// puts it in use, and for a Bucket counts its stored totals.
func seedGroupInventory(t *testing.T, backend server.Backend, selected extid.StorageID, location string) {
	t.Helper()
	ctx := t.Context()
	store := swathtest.RecordStore(t, backend)
	binding, err := store.InventoryAttachmentBinding(ctx, selected)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := checkInventory(ctx, binding, location)
	if err != nil {
		t.Fatal(err)
	}
	var listing storage.ImportedListing
	if RemoteLocation(location) {
		listing, err = importListings{}.ReadListing(ctx, location, binding, anyManifest)
	} else {
		listing, err = importListings{}.readReceived(ctx, folderAt(location), binding, anyManifest)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := swathtest.RecordResultInUse(ctx, store, selected, handle, swathtest.ResultOf(listing)); err != nil {
		t.Fatal(err)
	}
	if selected.Type == extid.Bucket {
		if _, err := backend.Service.AnalyzeInventory(ctx, selected, storage.FiguresOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}
