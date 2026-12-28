// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathtest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testobjectstore"
)

// LakeObjects are the objects every Bucket test starts from: keys at, in,
// beside and above a/b/, in three storage classes.
func LakeObjects() map[string]testobjectstore.Object {
	return map[string]testobjectstore.Object{
		"a":        {Size: 1, Class: "STANDARD"},
		"a/b":      {Size: 3, Class: "STANDARD"},
		"a/b/":     {Size: 0, Class: "STANDARD"},
		"a/b/keep": {Size: 5, Class: "STANDARD"},
		"a/b/old":  {Size: 7, Class: "GLACIER"},
		"a/b.txt":  {Size: 13, Class: "STANDARD"},
		"a/b0":     {Size: 2, Class: "STANDARD"},
		"a/c/x":    {Size: 17, Class: "GLACIER"},
		"e/f/only": {Size: 29, Class: "STANDARD_IA"},
		"z":        {Size: 19, Class: "STANDARD_IA"},
	}
}

// BucketRecord is a record with the S3 Bucket lake, read live at Store,
// anonymously, with its registered paths and a managed inventory in use.
type BucketRecord struct {
	Lister *ListerRecord
	Store  *testobjectstore.Store
	ID     extid.StorageID
}

// NewBucketRecord adds lake over a new test object store holding objects,
// registers each of registered with team=keep, and completes a managed
// inventory in use.
func NewBucketRecord(t *testing.T, open OpenBackend, objects map[string]testobjectstore.Object, registered ...string) BucketRecord {
	t.Helper()
	store := testobjectstore.New(t, "example-lake")
	for _, key := range slices.Sorted(maps.Keys(objects)) {
		store.Put(key, objects[key].Size, objects[key].Class)
	}
	return NewBucketRecordOn(t, open, store, registered...)
}

// NewBucketRecordOn is NewBucketRecord over an existing test object store.
func NewBucketRecordOn(t *testing.T, open OpenBackend, store *testobjectstore.Store, registered ...string) BucketRecord {
	t.Helper()
	return NewBucketRecordWithOptions(t, open, store, map[string]any{
		"region":       "us-east-1",
		"endpoint_url": store.URL,
		"path_style":   true,
	}, registered...)
}

// NewBucketRecordWithOptions adds lake over store using options, registers
// each of registered with team=keep, and completes a managed inventory in use.
func NewBucketRecordWithOptions(t *testing.T, open OpenBackend, store *testobjectstore.Store, options map[string]any, registered ...string) BucketRecord {
	t.Helper()
	record := BucketRecord{Lister: NewListerRecord(t, open), Store: store}
	payload, err := json.Marshal(map[string]any{
		"slug":         "lake",
		"uri":          "s3://example-lake",
		"options":      options,
		"anonymous":    true,
		"live_listing": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	status, added := record.Lister.Serve(http.MethodPost, "/api/v1/storage", string(payload))
	if status != http.StatusCreated {
		t.Fatalf("add lake: %d %v", status, added)
	}
	id, err := extid.ParseStorageID(At(added, "storage.id").(string))
	if err != nil {
		t.Fatal(err)
	}
	record.ID = id

	for _, path := range registered {
		record.Register(t, path)
	}
	record.List(t)
	return record
}

// Register registers path on lake tagged team=keep without a first refresh.
func (record BucketRecord) Register(t *testing.T, path string) {
	t.Helper()
	body := fmt.Sprintf(`{"path": %q, "tags": {"team": "keep"}, "refresh": false}`, path)
	if status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/paths", body); status != http.StatusCreated {
		t.Fatalf("register %s = %d %v", path, status, answer)
	}
}

// List creates a managed listing of the whole Bucket lake, waits for it to
// complete in use, and returns its inventory ID.
func (record BucketRecord) List(t *testing.T) string {
	t.Helper()
	status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/inventories", "{}")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := At(answer, "inventory.id").(string)
	if ended := record.Lister.WaitFor(t, id, "completed", "failed", "interrupted", "canceled"); ended["status"] != "completed" {
		t.Fatalf("listing = %v", ended)
	}
	return id
}

// Handle returns the stored InventoryHandleRecord of lake.
func (record BucketRecord) Handle(t *testing.T) storage.InventoryHandleRecord {
	t.Helper()
	handle, attached, err := record.Lister.Store.GetInventoryHandle(t.Context(), record.ID)
	if err != nil || !attached {
		t.Fatalf("handle = %v, %v", attached, err)
	}
	return handle
}

// Refresh refreshes path on lake through the record's refresher.
func (record BucketRecord) Refresh(t *testing.T, path string) storage.PathRefreshResult {
	t.Helper()
	result, err := record.Lister.Backend.Refresher.RefreshPath(t.Context(), record.ID, path, storage.PathRefreshRequest{})
	if err != nil {
		t.Fatalf("refresh %s: %v", path, err)
	}
	return result
}

// KeptAsItWas fails unless the inventory in use is still at before's version
// and no new files were written into its folder.
func (record BucketRecord) KeptAsItWas(t *testing.T, before storage.InventoryHandleRecord, files map[string]bool) {
	t.Helper()
	if after := record.Handle(t); after.ManifestSHA256 != before.ManifestSHA256 || !after.PublishedAt.Equal(before.PublishedAt) {
		t.Errorf("the inventory moved to %s, want it left at %s", after.ManifestSHA256, before.ManifestSHA256)
	}
	if written, _ := Added(files, FolderFiles(t, before.Location)); len(written) != 0 {
		t.Errorf("written into the inventory's folder: %v", written)
	}
}
