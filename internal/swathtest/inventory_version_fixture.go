// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathtest

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/swath/refresh"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// WriteInventoryVersion writes, with swath's refresh package, a version of
// the inventory at location, whose current manifest is the one digest
// names, in which the folder prefix ("data/") of the tree at root is
// listed again as it is now. It answers the version swath wrote.
func WriteInventoryVersion(t *testing.T, location, digest, root, prefix string) refresh.Result {
	t.Helper()
	directory, err := os.OpenFile(root, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = directory.Close() }()
	source, err := swathlocal.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Close() }()

	result, err := refresh.Prepare(t.Context(), refresh.Request{
		Source:             source,
		DatasetDir:         location,
		BaseManifestSHA256: digest,
		Prefix:             []byte(prefix),
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// VersionFile is the file under location that holds the manifest of the
// version digest names, which swath placed there.
func VersionFile(t *testing.T, location, digest string) string {
	t.Helper()
	found := ""
	err := filepath.WalkDir(location, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() && entry.Name() == digest+".json" {
			found = path
		}
		return err
	})
	if err != nil || found == "" {
		t.Fatalf("the manifest of version %s under %s: %q, %v", digest, location, found, err)
	}
	return found
}

// FolderFiles are the files under location, by their path relative to it.
func FolderFiles(t *testing.T, location string) map[string]bool {
	t.Helper()
	files := make(map[string]bool)
	err := filepath.WalkDir(location, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			relative, _ := filepath.Rel(location, path)
			files[relative] = true
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// PublishInventoryVersion moves the record of Filesystem id from the
// version expected of its inventory in use to the version digest, whose
// own totals are totals and coverage coverage, and whose manifest was
// published at publishedAt, with simple figures: the registered folder at
// folder, and the root, read at observedAt as directories of one file of
// 10 bytes.
func PublishInventoryVersion(t *testing.T, store *sqlite.Store, id extid.StorageID, inventoryID extid.Payload, expected, digest string, totals storage.InventoryTotals, coverage storage.InventoryCoverage, folder string, observedAt, publishedAt time.Time) {
	t.Helper()
	size := int64(10)
	directory := storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, Bytes: size, SizeBytes: &size}}
	observed := observedAt.UTC()
	update := storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: inventoryID, ManifestSHA256: expected},
		ManifestSHA256: digest,
		PublishedAt:    publishedAt,
		Totals:         totals,
		Coverage:       coverage,
		Read: storage.PathRead{
			StorageID: id,
			Path:      folder,
			Source:    storage.ObservationSourceLive,
			BeganAt:   observed,
			EndedAt:   observed,
			Captured:  map[string]bool{folder: true},
			Found:     map[string]storage.ObservationRecord{folder: directory},
		},
		Ancestors: []storage.AncestorObservation{{Path: "", Record: directory}},
	}
	if _, err := store.PublishInventoryVersion(t.Context(), id, update); err != nil {
		t.Fatal(err)
	}
}
