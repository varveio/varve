// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

func TestEntriesDefaultInventory(t *testing.T) {
	for _, use := range []bool{false, true} {
		name := "without_inventory"
		if use {
			name = "in_use"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			home := Home(filepath.Join(t.TempDir(), "home"))
			store, err := sqlite.Open(ctx, home.DatabasePath())
			if err != nil {
				t.Fatal(err)
			}
			record := composeOver(store, store, thisMachine(), localfs.NewSource("test"), home, "test", newCursorSecret(), listingread.Options{OpenLive: func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
				t.Error("opened a live lister")
				return nil, errors.New("unexpected live listing")
			}})
			backend := record.backend()
			t.Cleanup(func() {
				if err := closeAfterListings(backend, record.close)(); err != nil {
					t.Error(err)
				}
			})
			handler := NewAPIHandler(backend)
			wired := wiredRecord{Wired: swathtest.Wired{Handler: handler}, backend: backend, home: home}
			status, body := wired.Call(t, "POST", "/api/v1/storage", `{"kind":"bucket","protocol":"gcs","settings":{"bucket":"fixture-gcs"},"live_listing":true}`)
			if status != 201 {
				t.Fatalf("add bucket: %d %v", status, body)
			}
			id := body["storage"].(map[string]any)["id"].(string)
			var inventory string
			if use {
				status, result := wired.Importing(t, id, map[string]any{"location": swathtest.GCSListing(t), "use": true})
				if status != 201 {
					t.Fatalf("import: %d %v", status, result)
				}
				inventory = result["inventory"].(map[string]any)["id"].(string)
			}
			client, err := apiclient.Local(handler)
			if err != nil {
				t.Fatal(err)
			}
			response, err := client.ListEntriesWithResponse(ctx, id, &apiv1.ListEntriesParams{Path: new("")})
			if !use {
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Code() != apierr.CodeInventoryRequired || failure.Details()["reason"] != "no_inventory" {
					t.Fatalf("listEntries = %v, want INVENTORY_REQUIRED/no_inventory", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			page := response.JSON200
			if page == nil || len(page.Items) == 0 || page.Listing.Source != apiv1.SourceInventory || page.Listing.InventoryID == nil || string(*page.Listing.InventoryID) != inventory {
				t.Fatalf("listEntries = %s, want rows from inventory %s", response.Body, inventory)
			}
		})
	}
}
