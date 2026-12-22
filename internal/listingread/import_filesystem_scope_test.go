// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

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
				Source: test.root, Output: location, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true,
			}); err != nil {
				t.Fatal(err)
			}
			opened, err := openDataset(ctx, location, nil, nil, DatasetReads{})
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
