// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

func TestFilesystemSummaryUsesFolderRelativeScope(t *testing.T) {
	record := openV1Record(t)
	root := t.TempDir()
	folder := filepath.Join(root, "lab")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "a"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	disk := record.AddFilesystem(t, root)
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: folder, Output: dataset, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"lab/a", "lab-old"} {
		if _, err := record.Register(t.Context(), disk.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
	imported, err := record.ImportInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("import folder for summary = (%+v, %v), want in use", imported, err)
	}

	inside, err := record.Path(t.Context(), disk.ID, "lab/a")
	if err != nil || inside.Observation == nil || inside.Observation.InventoryID == nil || *inside.Observation.InventoryID != imported.Inventory.ID {
		t.Fatalf("inside observation = (%+v, %v), want imported inventory", inside.Observation, err)
	}
	for _, path := range []string{"", "lab-old"} {
		outside, err := record.Path(t.Context(), disk.ID, path)
		if err != nil || outside.Observation != nil {
			t.Fatalf("outside observation of %q = (%+v, %v), want none", path, outside.Observation, err)
		}
	}

	t.Run("folder", func(t *testing.T) {
		report, err := record.Client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{Path: new("lab")})
		if err != nil {
			t.Fatal(err)
		}
		if report.JSON200 == nil || report.JSON200.Subtree.FileCount == nil || *report.JSON200.Subtree.FileCount != 1 {
			t.Fatalf("summary of lab = %s, want one file", report.Body)
		}
	})
	t.Run("above", func(t *testing.T) {
		_, err := record.Client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.HTTPStatus() != 409 || refusal.Details()["reason"] != "outside_prefix" {
			t.Fatalf("summary of root = %v, want outside_prefix", err)
		}
	})
}
