// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/swathsource"
)

// filesystemListingTier selects the Swath tier that includes device and
// link identity on the platform that produces the fixture.
func filesystemListingTier() string {
	if storagepath.NativeWindows {
		return "links"
	}
	return "stat"
}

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
			disk := record.addFilesystem(t, root)
			listed := root
			if test.folderRelative && !test.bothPatterns {
				listed = folder
			}
			dataset := filepath.Join(t.TempDir(), "listing")
			if _, err := command.List(t.Context(), command.ListOptions{
				Source: listed, Output: dataset, Metadata: filesystemListingTier(), OneFileSystem: test.wholeDevice,
			}); err != nil {
				t.Fatal(err)
			}
			if !test.folderRelative || test.bothPatterns {
				editManifest(t, dataset, func(manifest map[string]any) {
					swath := swathExtension(manifest)
					if test.bothPatterns {
						swath["source"].(map[string]any)["uri"] = folder
					}
					swath["scope"] = map[string]any{"kind": "prefix", "prefix": "lab/"}
				})
			}

			imported, err := record.importInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{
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
				t.Fatalf("allocated = (%v, %d left out), want the listed sum and one entry left out for a folder-rooted listing, no entries left out otherwise", deref(got.Result.AllocatedBytes), got.Result.UnmeasuredEntries)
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
	disk := record.addFilesystem(t, root)
	if _, err := record.register(t.Context(), disk.ID, apiv1.CreatePathRequest{Path: "lab", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: folder, Output: dataset, Metadata: filesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	editManifest(t, dataset, func(manifest map[string]any) {
		swathExtension(manifest)["root_directory"] = map[string]any{"allocated_bytes": 4096}
	})

	imported, err := record.importInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil || imported.Inventory.Result == nil {
		t.Fatalf("import of lab = %+v, %v", imported.Inventory, err)
	}
	report, err := record.usage(t.Context(), disk.ID, apiv1.GetUsageParams{Path: new("lab")})
	if err != nil {
		t.Fatal(err)
	}
	// A refresh that names the listing stores the receipt's figures.
	if _, err := record.refresh(t.Context(), disk.ID, "lab", apiv1.RefreshRequest{InventoryID: &imported.Inventory.ID}); err != nil {
		t.Fatal(err)
	}
	registered, err := record.path(t.Context(), disk.ID, "lab")
	if err != nil || registered.Observation == nil || registered.Observation.Subtree == nil {
		t.Fatalf("path lab = %+v, %v, want stored totals", registered, err)
	}

	want := report.Subtree
	if want.AllocatedBytes == nil || want.UnmeasuredEntries != 1 {
		t.Fatalf("usage at lab = %s, want the listed sum and one unmeasured entry", asJSON(t, want))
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
				name, asJSON(t, got.allocated), got.unmeasured, *want.AllocatedBytes, want.UnmeasuredEntries)
		}
	}
}

func TestRecordedFilesystemScopeKeepsManifestSpelling(t *testing.T) {
	root := t.TempDir()
	source := inventorySource{kind: "local", root: root, schema: reader.LocalV1}
	for _, test := range []struct {
		name, uri, kind, prefix string
	}{
		{"folder root", filepath.Join(root, "LAB"), "whole", ""},
		{"root with prefix", root, "prefix", "LAB/"},
		{"root alias with prefix", filepath.Join(filepath.Dir(root), strings.ToUpper(filepath.Base(root))), "prefix", "LAB/"},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Now()
			metadata := reader.Metadata{
				SchemaID: reader.LocalV1, Swath: true, PublishedAt: &now,
				Source: &reader.SourceInfo{Kind: new("local"), URI: &test.uri},
				Scope:  &reader.Scope{Kind: &test.kind, Prefix: &test.prefix},
				Coverage: &reader.Coverage{
					Complete: new(true), StopReason: new("end_of_scope"),
					ListingStartedAt: &now, ListingFinishedAt: &now, Unreadable: new(int64(0)),
					Filters: []reader.Filter{{Filter: "one_file_system"}},
				},
			}
			if err := source.acceptRecordedScope(metadata, "lab"); err != nil {
				t.Fatalf("reopen a listing pinned at admission with disk spelling lab: %v", err)
			}
		})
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
	disk := record.addFilesystem(t, root)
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
				Source: listed, Output: location, Metadata: filesystemListingTier(), OneFileSystem: true,
			}); err != nil {
				t.Fatal(err)
			}
			editManifest(t, location, func(manifest map[string]any) {
				swath := swathExtension(manifest)
				uri := alias
				if layout == "root with prefix" {
					swath["scope"] = map[string]any{"kind": "prefix", "prefix": "lab/"}
				} else {
					uri = filepath.Join(alias, "LAB")
				}
				swath["source"].(map[string]any)["uri"] = uri
			})

			got, err := record.importInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: location})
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

func TestFilesystemRefreshTranslatesManifestKeys(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "LAB", "sub")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "a"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, root, manifestPrefix string
	}{
		{"folder root", filepath.Dir(folder), ""},
		{"root with prefix", root, "LAB"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			location := filepath.Join(t.TempDir(), "listing")
			if _, err := command.List(ctx, command.ListOptions{
				Source: test.root, Output: location, Metadata: filesystemListingTier(), OneFileSystem: true,
			}); err != nil {
				t.Fatal(err)
			}
			opened, err := openDataset(ctx, location, nil, nil, datasetReads{})
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Close()
			listed, err := swathsource.OpenInventory(opened.dataset)
			if err != nil {
				t.Fatal(err)
			}
			defer listed.Close()

			var key []byte
			if test.manifestPrefix != "" {
				key = []byte(test.manifestPrefix + "/")
			}
			scoped, err := newScopedLister(ctx, listed, key)
			if err != nil {
				t.Fatal(err)
			}
			observer := filesystemInventoryObserver{
				inventory: localfs.Inventory{
					Lister: scoped, ListedAt: *opened.dataset.Metadata().PublishedAt,
				},
				version: "test", scopePrefix: "lab", manifestPrefix: test.manifestPrefix,
			}
			paths := []string{"lab", "lab/sub"}
			results, err := observer.ObserveMany(ctx, observation.Target{Path: "lab"}, paths, observation.Limits{})
			if err != nil || len(results) != len(paths) {
				t.Fatalf("observe lab = (%+v, %v), want two results", results, err)
			}
			for i, got := range results {
				stats := got.Result.Stats
				var unmeasured int64
				if i == 0 && test.manifestPrefix == "" {
					unmeasured = 1
				}
				if got.Path != paths[i] || stats == nil || stats.Count != 1 || stats.UnmeasuredEntries != unmeasured {
					t.Errorf("observation %d = (%q, %+v), want one file at %q and %d unmeasured entries", i, got.Path, stats, paths[i], unmeasured)
				}
			}
		})
	}
}

func TestFilesystemPrefixFiguresWithUnknownDevice(t *testing.T) {
	unknown := dirRow("lab/unknown/")
	unknown.Device = nil
	rows := listedRows{dirRow("lab/"), fileRow("lab/a", 2, settleOld), unknown}
	coverage := reader.Coverage{
		Complete: new(true), StopReason: new("end_of_scope"), Unreadable: new(int64(0)),
		Exclusions: []string{}, Filters: []reader.Filter{{Filter: "one_file_system"}},
	}
	figures, err := tallyFilesystemScope(t.Context(), rows, 3, []byte("lab/"), new(listedDevice), maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	if full, unread, err := listingCoverage(t.Context(), coverage, figures, inventorySource{kind: "local"}, false, true, nil); err != nil || full || unread != nil {
		t.Fatalf("prefix with an unknown-device directory: full = %t, unread = %v; want truncated without unread-only evidence", full, unread)
	}
	if figures.entries != 3 || figures.files != 1 || figures.allocated == nil || *figures.allocated != 8192 {
		t.Fatalf("prefix must account for all rows and keep only verified blocks: %+v", figures)
	}
}
