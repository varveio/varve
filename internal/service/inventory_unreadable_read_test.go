// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

func TestBucketInventoryReadRefusesInvalidParquet(t *testing.T) {
	ctx := t.Context()
	record := openV1Record(t)
	bucket, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{
		Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolS3), Settings: swathtest.NewStorageSettings(apiv1.NewS3Bucket{Bucket: "fixture-bucket", Region: "us-east-1"}),
		LiveListing: new(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := bucket.Storage.ID
	location := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
	imported, err := record.ImportInventory(ctx, id, apiv1.ImportInventoryRequest{Location: location})
	if err != nil {
		t.Fatal(err)
	}
	if !imported.Inventory.InUse {
		t.Fatalf("inventory was not put in use: %+v", imported.Inventory.UseError)
	}
	swathtest.DamageInventoryKeyPage(t, location)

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
		_, err := record.Entries(t.Context(), id, apiv1.ListEntriesParams{Source: new(apiv1.SourceInventory), Limit: new(1)})
		assertRefusal(t, err)
	})
	t.Run("getUsage", func(t *testing.T) {
		_, err := record.Usage(t.Context(), id, apiv1.GetUsageParams{})
		assertRefusal(t, err)
	})
}
