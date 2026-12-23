// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

// TestImportNamesOnlyCountsItsFiles imports a complete listing of names
// alone: its files are counted, their length and space on disk are
// unknown, and the listing, which read every entry, is full, in the import
// and in the inventory read back.
func TestImportNamesOnlyCountsItsFiles(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)

	imported, err := selected.ImportInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: swathtest.LocalAt(t, swathtest.LocalNames, root), Use: new(false)})
	if err != nil {
		t.Fatal(err)
	}
	shown, err := selected.Inventory(ctx, imported.Inventory.ID)
	if err != nil {
		t.Fatal(err)
	}

	for _, item := range []apiv1.Inventory{imported.Inventory, shown} {
		result := item.Result
		if result == nil || result.Coverage != apiv1.CoverageFull || result.FileCount != 6 || result.SizeBytes != nil || result.AllocatedBytes != nil {
			t.Fatalf("result = %+v, want full, 6 files, no length and no space on disk", result)
		}
	}
}

// TestImportNamesOnlyFoldersSumsNoLength imports a complete listing of
// names alone that holds folders and no file: the length of no file is
// known to be 0, and the space on disk stays unknown, in the import and in
// the inventory read back.
func TestImportNamesOnlyFoldersSumsNoLength(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "c"), 0o755); err != nil {
		t.Fatal(err)
	}

	// swath's typed List has no names tier: the root is listed at the stat
	// tier and its manifest marked names, which counting by name, reading
	// only each entry's kind, cannot tell apart.
	location := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(ctx, swath.ListOptions{Source: root, Output: location, Stderr: io.Discard}); err != nil {
		t.Fatalf("fixture listing: %v", err)
	}
	swathtest.EditManifest(t, location, func(manifest map[string]any) {
		swathtest.Extension(manifest)["collected"] = map[string]any{"metadata": "names", "columns": []any{}}
	})

	imported, err := selected.ImportInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: location, Use: new(false)})
	if err != nil {
		t.Fatal(err)
	}
	shown, err := selected.Inventory(ctx, imported.Inventory.ID)
	if err != nil {
		t.Fatal(err)
	}

	for _, item := range []apiv1.Inventory{imported.Inventory, shown} {
		result := item.Result
		if result == nil || result.Coverage != apiv1.CoverageFull || result.FileCount != 0 || result.SizeBytes == nil || *result.SizeBytes != 0 || result.AllocatedBytes != nil {
			t.Fatalf("result = %+v, want full, no file, length 0 and no space on disk", result)
		}
	}
}
