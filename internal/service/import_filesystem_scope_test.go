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

func TestImportFilesystemFolderScope(t *testing.T) {
	for _, test := range []struct {
		name           string
		folderRelative bool
		bothPatterns   bool
		wholeDevice    bool
		refusal        string
		cause          any
	}{
		{name: "folder root", folderRelative: true, wholeDevice: true},
		{name: "root with prefix", wholeDevice: true},
		{name: "both patterns", folderRelative: true, bothPatterns: true, wholeDevice: true, refusal: "scoped"},
		{name: "no device filter", folderRelative: true, refusal: "scoped", cause: "not_one_filesystem"},
		{name: "root with prefix, no device filter", refusal: "scoped", cause: "not_one_filesystem"},
		{name: "both patterns, no device filter", folderRelative: true, bothPatterns: true, refusal: "scoped"},
		{name: "empty folder root", folderRelative: true, wholeDevice: true, refusal: "other_storage"},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := openV1Record(t)
			root := t.TempDir()
			folder := filepath.Join(root, "lab")
			if err := os.Mkdir(folder, 0o755); err != nil {
				t.Fatal(err)
			}
			if test.name != "empty folder root" {
				if err := os.WriteFile(filepath.Join(folder, "a"), []byte("data"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			disk := record.AddFilesystem(t, root)
			listed := root
			if test.folderRelative && !test.bothPatterns {
				listed = folder
			}
			dataset := filepath.Join(t.TempDir(), "listing")
			if _, err := command.List(t.Context(), command.ListOptions{
				Source: listed, Output: dataset, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: test.wholeDevice,
			}); err != nil {
				t.Fatal(err)
			}
			if !test.folderRelative || test.bothPatterns {
				swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
					swath := swathtest.Extension(manifest)
					if test.bothPatterns {
						swath["source"].(map[string]any)["uri"] = folder
					}
					swath["scope"] = map[string]any{"kind": "prefix", "prefix": "lab/"}
				})
			}

			imported, err := record.ImportInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{
				Location: dataset, Use: new(false),
			})
			if test.refusal != "" {
				var refusal *apierr.Error
				if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory || refusal.Details()["reason"] != test.refusal || refusal.Details()["cause"] != test.cause {
					t.Fatalf("import error = %v, want INVALID_INVENTORY %s, cause %v", err, test.refusal, test.cause)
				}
				if got := record.inventoriesOf(t, disk.ID); len(got) != 0 {
					t.Fatalf("inventories after refusal = %+v, want none", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("import of lab: %v", err)
			}
			got := imported.Inventory
			if got.ScopePrefix == nil || *got.ScopePrefix != "lab" || got.Result == nil ||
				got.Result.FileCount != 1 {
				t.Fatalf("inventory = %+v, want one file scoped to lab", got)
			}
			if unmeasured := int64(0); test.folderRelative && (got.Result.AllocatedBytes == nil || got.Result.UnmeasuredEntries != 1) ||
				!test.folderRelative && got.Result.UnmeasuredEntries != unmeasured {
				t.Fatalf("allocated = (%v, %d left out), want the listed sum and one entry left out for a folder-rooted listing, no entries left out otherwise", swathtest.Deref(got.Result.AllocatedBytes), got.Result.UnmeasuredEntries)
			}
		})
	}
}

// TestImportFolderRootedReceiptLeavesOutRootFacts checks a listing rooted
// at the folder whose manifest records the space on disk of that root
// directory: the receipt and the folder's stored totals give what usage
// at the folder gives, the listed sum with the folder's own entry
// unmeasured.
func TestImportFolderRootedReceiptLeavesOutRootFacts(t *testing.T) {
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
	if _, err := record.Register(t.Context(), disk.ID, apiv1.CreatePathRequest{Path: "lab", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: folder, Output: dataset, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
		swathtest.Extension(manifest)["root_directory"] = map[string]any{"allocated_bytes": 4096}
	})

	imported, err := record.ImportInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil || imported.Inventory.Result == nil {
		t.Fatalf("import of lab = %+v, %v", imported.Inventory, err)
	}
	report, err := record.Usage(t.Context(), disk.ID, apiv1.GetUsageParams{Path: new("lab")})
	if err != nil {
		t.Fatal(err)
	}
	// A refresh that names the listing stores the receipt's figures.
	if _, err := record.Refresh(t.Context(), disk.ID, "lab", apiv1.RefreshRequest{InventoryID: &imported.Inventory.ID}); err != nil {
		t.Fatal(err)
	}
	registered, err := record.Path(t.Context(), disk.ID, "lab")
	if err != nil || registered.Observation == nil || registered.Observation.Subtree == nil {
		t.Fatalf("path lab = %+v, %v, want stored totals", registered, err)
	}

	want := report.Subtree
	if want.AllocatedBytes == nil || want.UnmeasuredEntries != 1 {
		t.Fatalf("usage at lab = %s, want the listed sum and one unmeasured entry", swathtest.AsJSON(t, want))
	}
	receipt := imported.Inventory.Result
	stored := registered.Observation.Subtree
	for name, got := range map[string]struct {
		allocated  *int64
		unmeasured int64
	}{
		"receipt": {receipt.AllocatedBytes, receipt.UnmeasuredEntries},
		"path":    {stored.AllocatedBytes, stored.UnmeasuredEntries},
	} {
		if got.allocated == nil || *got.allocated != *want.AllocatedBytes || got.unmeasured != want.UnmeasuredEntries {
			t.Errorf("%s: allocated_bytes = %s with %d unmeasured, want %d with %d as usage at lab",
				name, swathtest.AsJSON(t, got.allocated), got.unmeasured, *want.AllocatedBytes, want.UnmeasuredEntries)
		}
	}
}

func TestFilesystemImportRootAliasNeedsDiskIdentity(t *testing.T) {
	record := openV1Record(t)
	parent := t.TempDir()
	root := filepath.Join(parent, "work")
	folder := filepath.Join(root, "lab")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "a"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	disk := record.AddFilesystem(t, root)
	alias := filepath.Join(parent, "WORK")
	_, err := os.Stat(alias)
	foldsCase := err == nil
	if !foldsCase {
		if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		// Even an existing case variant on the same device is another root.
		if err := os.Mkdir(alias, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	for _, layout := range []string{"folder root", "root with prefix"} {
		t.Run(layout, func(t *testing.T) {
			location := filepath.Join(t.TempDir(), "listing")
			listed := folder
			if layout == "root with prefix" {
				listed = root
			}
			if _, err := command.List(t.Context(), command.ListOptions{
				Source: listed, Output: location, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true,
			}); err != nil {
				t.Fatal(err)
			}
			swathtest.EditManifest(t, location, func(manifest map[string]any) {
				swath := swathtest.Extension(manifest)
				uri := alias
				if layout == "root with prefix" {
					swath["scope"] = map[string]any{"kind": "prefix", "prefix": "lab/"}
				} else {
					uri = filepath.Join(alias, "LAB")
				}
				swath["source"].(map[string]any)["uri"] = uri
			})

			got, err := record.ImportInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: location})
			if !foldsCase {
				var refusal *apierr.Error
				if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory ||
					refusal.Details()["reason"] != "other_storage" {
					t.Fatalf("import with a distinct root = %v, want INVALID_INVENTORY other_storage", err)
				}
				return
			}
			if err != nil || !got.Inventory.InUse || got.Inventory.ScopePrefix == nil || *got.Inventory.ScopePrefix != "lab" {
				t.Fatalf("import via an alternate root spelling = (%+v, %v), want lab in use", got, err)
			}
		})
	}
}
