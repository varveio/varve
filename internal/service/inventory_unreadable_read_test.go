// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

func TestFilesystemInventoryReadRefusesInvalidParquet(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	location := localDatasetAt(t, localFixture, root)
	binding := inventorySource{kind: "local", root: root, schema: reader.LocalV1, resource: "Filesystem"}
	opened, err := openSwathListing(ctx, location, binding, datasetReads{})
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

	damageInventoryKeyPage(t, location)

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

func TestBucketInventoryReadRefusesInvalidParquet(t *testing.T) {
	ctx := t.Context()
	record := openV1Record(t)
	bucket, err := record.addStorage(ctx, apiv1.CreateStorageRequest{
		Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolS3), Settings: newStorageSettings(apiv1.NewS3Bucket{Bucket: "fixture-bucket", Region: "us-east-1"}),
		LiveListing: new(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := bucket.Storage.ID
	location := copySwathTestDataset(t, swathFixture(t, s3Fixture))
	imported, err := record.importInventory(ctx, id, apiv1.ImportInventoryRequest{Location: location})
	if err != nil {
		t.Fatal(err)
	}
	if !imported.Inventory.InUse {
		t.Fatalf("inventory was not put in use: %+v", imported.Inventory.UseError)
	}
	damageInventoryKeyPage(t, location)

	want := map[string]any{
		"storage_id":   id,
		"inventory_id": imported.Inventory.ID,
		"reason":       "unreadable",
	}
	assertRefusal := func(t *testing.T, err error) {
		t.Helper()
		var refusal *apierr.Error
		if !errors.As(err, &refusal) {
			t.Fatalf("read error = %v, want a portable refusal", err)
		}
		if refusal.HTTPStatus() != http.StatusConflict || refusal.Code() != apierr.CodeInventoryNotUsable || !reflect.DeepEqual(refusal.Details(), want) {
			t.Fatalf("response = %d %s %q %v, want 409 INVENTORY_NOT_USABLE %v", refusal.HTTPStatus(), refusal.Code(), refusal.Message(), refusal.Details(), want)
		}
	}

	t.Run("listEntries", func(t *testing.T) {
		_, err := record.entries(t.Context(), id, apiv1.ListEntriesParams{Source: new(apiv1.SourceInventory), Limit: new(1)})
		assertRefusal(t, err)
	})
	t.Run("getUsage", func(t *testing.T) {
		_, err := record.usage(t.Context(), id, apiv1.GetUsageParams{})
		assertRefusal(t, err)
	})
}

func damageInventoryKeyPage(t *testing.T, location string) {
	t.Helper()
	part, err := os.OpenFile(filepath.Join(location, "data", "part-00000.parquet"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	// This fixture's first key data page starts after the four-byte magic.
	// Keep the part length, footer and manifest intact.
	const keyPageOffset = 4
	_, writeErr := part.WriteAt(make([]byte, 16), keyPageOffset)
	if err := errors.Join(writeErr, part.Close()); err != nil {
		t.Fatal(err)
	}
}
