// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestAShownInventoryIsProbedWhereItsFilesAre shows an interrupted managed
// inventory with no resume reason, so that only its folder decides whether
// it is resumable. Of a record on no machine's disk it is shown at
// /inventories/<storage>/<inventory>, and is resumable while its folder under
// ListingHome is there.
func TestAShownInventoryIsProbedWhereItsFilesAre(t *testing.T) {
	record := storedInventory(storage.InventoryInterrupted)
	backend := Backend{NoHome: true, ListingHome: t.TempDir()}
	shownAt := "/inventories/" + record.StorageID.String() + "/" + extid.NewInventoryID(record.ID).String()

	for _, there := range []bool{false, true} {
		if there {
			if err := os.MkdirAll(storage.InventoryFolder(backend.ListingHome, record.StorageID, record.ID), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		inventory, err := backend.showInventory(record)
		if err != nil {
			t.Fatal(err)
		}
		if inventory.ResumeReason != nil || *inventory.Location != shownAt || inventory.Resumable != there {
			t.Errorf("with its folder there %t: resumable %t, reason %v, at %s, want resumable %t at %s", there, inventory.Resumable, inventory.ResumeReason, *inventory.Location, there, shownAt)
		}
	}
}

// TestAManagedReceiptWithoutItsIDIsNotShown maps a storage whose managed
// or received inventory in use has no ID. Of a record on no machine's disk
// the storage is INTERNAL, its answer naming no folder. With its ID it is
// shown at /inventories/<storage>/<inventory>.
func TestAManagedReceiptWithoutItsIDIsNotShown(t *testing.T) {
	const recorded = "/srv/varve/listings/secret"
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	for name, received := range map[string]bool{"managed": false, "received": true} {
		t.Run(name, func(t *testing.T) {
			resource := storage.Resource{
				Filesystem: &storage.FilesystemRecord{ID: extid.Payload{3}, CurrentLocator: storage.FormatFilesystemLocator(t.TempDir()), CreatedAt: now, UpdatedAt: now},
				InventoryHandle: &storage.InventoryHandleRecord{
					Managed: !received, Received: received, Location: recorded, ManifestSHA256: strings.Repeat("ab", 32), AttachedAt: now, PublishedAt: now,
				},
			}

			shown := Backend{NoHome: true, ListingHome: t.TempDir()}
			_, err := shown.storageFromResource(resource)
			var failure *apierr.Error
			envelope, marshalErr := json.Marshal(errorBody(err))
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeInternal || marshalErr != nil || strings.Contains(string(envelope), recorded) {
				t.Fatalf("without its ID: %v, answered %s (%v), want INTERNAL naming no folder", err, envelope, marshalErr)
			}

			id := extid.Payload{9}
			resource.InventoryHandle.InventoryID = &id
			withID, err := shown.storageFromResource(resource)
			want := "/inventories/" + resource.ID().String() + "/" + extid.NewInventoryID(id).String()
			if err != nil || *withID.InventoryUse.Location != want {
				t.Fatalf("with its ID: %v, %v, want it at %s", withID.InventoryUse, err, want)
			}
		})
	}
}
