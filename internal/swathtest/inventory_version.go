// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathtest

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// AppendByte appends one byte to the file name.
func AppendByte(t *testing.T, name string) {
	t.Helper()
	file, err := os.OpenFile(name, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(" "); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// VersionedRecord is a record whose Filesystem work holds README (7 bytes),
// data/a.txt (6 bytes), data/sub/b.bin (5000 bytes) and other/c.txt (10 bytes),
// with data registered and tagged team=keep, before two managed whole-storage
// listings: Older, then Current, which is in use.
type VersionedRecord struct {
	Lister  *ListerRecord
	ID      extid.StorageID
	Work    string
	Older   string
	Current string
}

// NewVersionedRecord builds a VersionedRecord opened through open.
func NewVersionedRecord(t *testing.T, open OpenBackend) VersionedRecord {
	t.Helper()
	work := t.TempDir()
	for name, size := range map[string]int{"README": 7, "data/a.txt": 6, "data/sub/b.bin": 5000, "other/c.txt": 10} {
		path := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	record := VersionedRecord{Lister: OpenListerRecord(t, t.TempDir(), work, open), Work: work}
	_, described := record.Lister.Serve(http.MethodGet, "/api/v1/storage/work", "")
	id, err := extid.ParseStorageID(described["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	record.ID = id
	if status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path": "data", "tags": {"team": "keep"}, "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("register data = %d %v", status, answer)
	}

	record.Older = record.List(t)
	record.Current = record.List(t)
	if handle := record.Handle(t); !handle.Managed || extid.NewInventoryID(*handle.InventoryID).String() != record.Current {
		t.Fatalf("handle = %+v, want the managed listing %s", handle, record.Current)
	}
	return record
}

// List makes a managed listing of the whole Filesystem, which completes in use,
// and returns its inventory ID.
func (record VersionedRecord) List(t *testing.T) string {
	t.Helper()
	status, answer := record.Lister.Create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := At(answer, "inventory.id").(string)
	if ended := record.Lister.WaitFor(t, id, "completed", "failed", "interrupted", "canceled"); ended["status"] != "completed" {
		t.Fatalf("listing = %v", ended)
	}
	return id
}

// Use puts the inventory id in use by name, as a listing that counted no file
// is not put in use by itself in place of one that did.
func (record VersionedRecord) Use(t *testing.T, id string) {
	t.Helper()
	if status, answer := record.Lister.Serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+id+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage with inventory_id = %d %v", status, answer)
	}
}

// Handle returns the stored InventoryHandleRecord of the Filesystem work.
func (record VersionedRecord) Handle(t *testing.T) storage.InventoryHandleRecord {
	t.Helper()
	handle, attached, err := record.Lister.Store.GetInventoryHandle(t.Context(), record.ID)
	if err != nil || !attached {
		t.Fatalf("handle = %v, %v", attached, err)
	}
	return handle
}

// Version writes and publishes a full-coverage version of the inventory in use
// in which data/ is listed again, returning its manifest digest.
func (record VersionedRecord) Version(t *testing.T) string {
	t.Helper()
	return record.VersionCovering(t, storage.InventoryCoverageFull)
}

// VersionCovering is Version with coverage recorded on the published version.
func (record VersionedRecord) VersionCovering(t *testing.T, coverage storage.InventoryCoverage) string {
	t.Helper()
	handle := record.Handle(t)
	if handle.ListingFinishedAt == nil {
		t.Fatal("inventory in use has no listing finish time")
	}

	version := WriteInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.Work, "data/")
	files, bytes := int64(4), int64(5117)
	totals := storage.InventoryTotals{ObjectCount: &files, TotalBytes: &bytes}
	PublishInventoryVersion(t, record.Lister.Store, record.ID, *handle.InventoryID, handle.ManifestSHA256, version.ManifestSHA256, totals, coverage, "data", *handle.ListingFinishedAt, version.PublishedAt)
	return version.ManifestSHA256
}
