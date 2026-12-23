// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

func TestInventoryNextPageRefusesMovedListing(t *testing.T) {
	ctx := t.Context()
	record := openV1RecordAt(t, Home(t.TempDir()))
	created, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: swathtest.NewStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"})})
	if err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, created.Storage)
	location := swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))
	imported, err := record.ImportInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: location})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("import = (%+v, %v), want an inventory in use", imported.Inventory, err)
	}

	request := explore.EntriesRequest{Limit: 1}
	page, err := record.backend.Explore.ListEntries(ctx, id, "", request)
	if err != nil || len(page.Items) != 1 || page.NextCursor == nil {
		t.Fatalf("first page has %d rows, cursor %v, error %v", len(page.Items), page.NextCursor, err)
	}
	if err := os.Rename(location, location+".moved"); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}

	request.Cursor = page.NextCursor
	_, err = record.backend.Explore.ListEntries(ctx, id, "", request)
	want := map[string]any{"storage_id": id.String(), "inventory_id": string(imported.Inventory.ID), "reason": "unreadable"}
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || !reflect.DeepEqual(refusal.Details(), want) {
		t.Fatalf("next page = %v, want INVENTORY_NOT_USABLE with details %v", err, want)
	}
}
