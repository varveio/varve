// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// refreshVersion writes size bytes at name, refreshes data, which writes
// a version of the inventory in use, and answers that version's digest.
func (record versionedRecord) refreshVersion(t *testing.T, name string, size int) string {
	t.Helper()
	before := record.handle(t).ManifestSHA256
	record.write(t, name, size)
	record.refresh(t, "data", storage.PathRefreshRequest{})
	after := record.handle(t).ManifestSHA256
	if after == before {
		t.Fatalf("the refresh of data after writing %s wrote no version", name)
	}
	return after
}

// currentOf is swath's CURRENT in the folder location, "" when absent.
func currentOf(t *testing.T, location string) string {
	t.Helper()
	current, err := refresh.Current(t.Context(), location)
	if err != nil {
		t.Fatalf("CURRENT in the inventory's folder: %v", err)
	}
	return current
}

// openedVersion is the digest of the version swath's reader opens in the
// folder location, as swath's own commands open it.
func openedVersion(t *testing.T, location string) string {
	t.Helper()
	dataset, err := reader.OpenDir(t.Context(), location, seekparquet.OpenOptions{})
	if err != nil {
		t.Fatalf("open the inventory's folder: %v", err)
	}
	defer func() { _ = dataset.Close() }()
	return dataset.Metadata().Manifest.ManifestSHA256
}

// TestRefreshesPointCurrentAtTheRecordsVersion: after two refreshes write
// two versions, swath's CURRENT names the version the record names,
// swath's reader opens that version, and the inventory's stored bytes,
// measured from its first manifest, stay known. Swath's prune of the folder then
// keeps the first manifest and that version, and drops the version
// between them.
func TestRefreshesPointCurrentAtTheRecordsVersion(t *testing.T) {
	record := newVersionedRecord(t)
	location := record.handle(t).Location
	first := record.refreshVersion(t, "data/new.txt", 3)
	second := record.refreshVersion(t, "data/two.txt", 4)

	if current := currentOf(t, location); current != second {
		t.Fatalf("CURRENT = %q, want the record's version %s", current, second)
	}
	if opened := openedVersion(t, location); opened != second {
		t.Fatalf("swath opens version %s, want the record's %s", opened, second)
	}
	if stored, ok := record.lister.Inventory(t, record.current)["stored_bytes"].(float64); !ok || stored <= 0 {
		t.Fatalf("stored bytes with CURRENT present = %v, want them measured", record.lister.Inventory(t, record.current)["stored_bytes"])
	}

	if err := refresh.Prune(t.Context(), location, nil); err != nil {
		t.Fatalf("prune: %v", err)
	}
	files := swathtest.FolderFiles(t, location)
	if !files["manifest.json"] {
		t.Fatalf("files after prune: %v, want manifest.json", files)
	}
	swathtest.VersionFile(t, location, second)
	for name := range files {
		if strings.HasSuffix(name, first+".json") {
			t.Fatalf("files after prune: %v, want version %s dropped", files, first)
		}
	}
	if opened := openedVersion(t, location); opened != second {
		t.Fatalf("after prune swath opens version %s, want the record's %s", opened, second)
	}
}

// TestAPointerThatDoesNotMoveLeavesTheRefresh: swath fails to move CURRENT
// as it can when its .swath/lock is not found (swath#771). The refresh
// still succeeds, the record and Varve's reads have the new version, and
// CURRENT stays one version behind.
func TestAPointerThatDoesNotMoveLeavesTheRefresh(t *testing.T) {
	record := newVersionedRecord(t)
	location := record.handle(t).Location
	first := record.refreshVersion(t, "data/new.txt", 3)

	moved := setCurrent
	t.Cleanup(func() { setCurrent = moved })
	setCurrent = func(context.Context, string, string, string) error {
		return fmt.Errorf("refresh: %w", &fs.PathError{Op: "openat", Path: ".swath/lock", Err: syscall.ENOENT})
	}
	second := record.refreshVersion(t, "data/two.txt", 4)

	if current := currentOf(t, location); current != first {
		t.Fatalf("CURRENT = %q, want it one version behind, at %s", current, first)
	}
	var keys []string
	for _, entry := range listFilesystemInventory(t, &v1Record{backend: record.lister.backend}, record.id, "data", 10) {
		keys = append(keys, entryKey(entry))
	}
	if !slices.Contains(keys, "data/two.txt") {
		t.Fatalf("entries of data at version %s: %q, want data/two.txt", second, keys)
	}
}

// TestAMalformedCurrentBlocksNeitherRefreshNorRemoval: a CURRENT that is
// not a snapshot pointer in a managed listing's folder stays through a
// refresh, which writes and publishes its version, and the removal of the
// inventory removes it with every other file of the inventory.
func TestAMalformedCurrentBlocksNeitherRefreshNorRemoval(t *testing.T) {
	record := newVersionedRecord(t)
	location := record.handle(t).Location
	pointer := filepath.Join(location, "CURRENT")
	if err := os.WriteFile(pointer, []byte("malformed\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	record.refreshVersion(t, "data/new.txt", 3)
	if held, err := os.ReadFile(pointer); err != nil || string(held) != "malformed\n" {
		t.Fatalf("CURRENT after the refresh = %q, %v, want it as it was", held, err)
	}

	record.list(t)
	if status, answer := record.lister.serve(http.MethodDelete, "/api/v1/inventories/"+record.current, ""); status != http.StatusOK {
		t.Fatalf("deleteInventory = %d %v", status, answer)
	}
	if _, err := os.Lstat(location); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the inventory's folder after deleteInventory: %v, want it gone", err)
	}
}
