// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

func TestFilesystemInventoryReadRefusesInvalidParquet(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	location := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	binding := inventorySource{kind: "local", root: root, schema: reader.LocalV1, resource: "Filesystem"}
	opened, err := openSwathListing(ctx, location, binding, DatasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	inventoryID := extid.Payload{2}
	handle := storage.InventoryHandleRecord{
		Location:       location,
		PublishedAt:    opened.published,
		ManifestSHA256: opened.manifest,
		InventoryID:    &inventoryID,
	}
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}

	swathtest.DamageInventoryKeyPage(t, location)

	source := newListingSource(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = source.Close() })
	_, err = source.readInventory(ctx, binding, id, handle, 0, func(_ context.Context, limited context.Context, inventory swathsource.Inventory, _ reader.Metadata, _ rootDevice, _ prefixRows) (bool, error) {
		_, err := inventory.Page(limited, listing.PageRequest{Limit: 1})
		return false, err
	})

	want := map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(inventoryID).String(),
		"reason":       "unreadable",
	}
	var refusal *apierr.Error
	if !errors.As(err, &refusal) {
		t.Fatalf("read error = %v, want a portable refusal", err)
	}
	if refusal.Code() != apierr.CodeInventoryNotUsable || !reflect.DeepEqual(refusal.Details(), want) {
		t.Fatalf("read error = %s %v, want INVENTORY_NOT_USABLE %v", refusal.Code(), refusal.Details(), want)
	}
}
