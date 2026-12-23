// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

// TestInventoryAttachmentAcrossLocations imports a Filesystem's listing
// stored in a bucket: where a dataset is stored is not what it lists.
func TestInventoryAttachmentAcrossLocations(t *testing.T) {
	ctx := context.Background()
	record := openV1Record(t)
	filesystem, root := record.InventoryFilesystem(t)
	swathtest.ServeS3(t, swathtest.RefreshableDatasetAt(t, swathtest.LocalEntries, root))

	imported, err := record.ImportInventory(ctx, filesystem.ID, apiv1.ImportInventoryRequest{Location: "s3://datasets/run/"})
	if err != nil {
		t.Fatalf("Filesystem inventory in a bucket: %v", err)
	}
	if !imported.Created || !imported.Inventory.InUse {
		t.Fatalf("S3-hosted Filesystem inventory: created %t, in use %t, use error %+v", imported.Created, imported.Inventory.InUse, imported.Inventory.UseError)
	}
}
