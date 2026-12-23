// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

// TestARefreshNamingItsInventoryReadsThatOneOrNone covers a client that
// refreshes from the listing it just made: when another inventory came
// into use meanwhile, the refresh is INVENTORY_CONFLICT and publishes
// nothing, never reading the other one; naming the one in use reads it.
func TestARefreshNamingItsInventoryReadsThatOneOrNone(t *testing.T) {
	ctx := context.Background()
	record := openV1Record(t)
	id := record.gcsTestBucket(t, true).ID
	first, err := record.ImportInventory(ctx, id, apiv1.ImportInventoryRequest{Location: swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))})
	if err != nil {
		t.Fatal(err)
	}
	// Another listing comes into use after the first was looked at.
	second, err := record.ImportInventory(ctx, id, apiv1.ImportInventoryRequest{Location: swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))})
	if err != nil || !second.Inventory.InUse {
		t.Fatalf("second import = (%+v, %v)", second, err)
	}
	if _, err := record.Register(ctx, id, apiv1.CreatePathRequest{Path: "a/"}); err != nil {
		t.Fatal(err)
	}
	before, err := record.Path(ctx, id, "a/")
	if err != nil || before.Observation == nil {
		t.Fatalf("root before = (%+v, %v)", before, err)
	}

	from := apiv1.SourceInventory
	_, err = record.Refresh(ctx, id, "a/", apiv1.RefreshRequest{Source: &from, ExpectedInventoryID: &first.Inventory.ID})
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInventoryConflict || portable.Details()["expected_inventory_id"] != first.Inventory.ID {
		t.Fatalf("refresh expecting the earlier inventory = %v, want INVENTORY_CONFLICT", err)
	}
	after, err := record.Path(ctx, id, "a/")
	if err != nil || after.Observation == nil || !after.Observation.ObservedAt.Equal(before.Observation.ObservedAt.Time) {
		t.Fatalf("path after a refused refresh = (%+v, %v), want it unchanged", after, err)
	}

	response, err := record.Refresh(ctx, id, "a/", apiv1.RefreshRequest{Source: &from, ExpectedInventoryID: &second.Inventory.ID})
	if err != nil || response.InventoryID == nil || *response.InventoryID != second.Inventory.ID {
		t.Fatalf("refresh expecting the inventory in use = (%+v, %v)", response, err)
	}

	for _, test := range []struct {
		name    string
		request apiv1.RefreshRequest
		code    apierr.Code
	}{
		{"unparseable", apiv1.RefreshRequest{Source: &from, ExpectedInventoryID: new("inv_x")}, apierr.CodeInvalidRequest},
		{"without from", apiv1.RefreshRequest{ExpectedInventoryID: &second.Inventory.ID}, apierr.CodeInvalidRequest},
	} {
		_, err := record.Refresh(ctx, id, "a/", test.request)
		if !errors.As(err, &portable) || portable.Code() != test.code {
			t.Errorf("%s: %v, want %s", test.name, err, test.code)
		}
	}
}
