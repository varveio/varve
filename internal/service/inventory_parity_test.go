// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/testtemp"
)

func TestInventoryListFollowsPagesAndFilters(t *testing.T) {
	record := newListerRecord(t)
	completed := record.completedInventory(t)["id"]
	failed := record.recordOrphan(t)
	folder := filepath.Join(record.home.InventoriesDirectory(), record.workID(t).String())
	if err := os.Rename(folder, folder+".aside"); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}
	if err := os.WriteFile(folder, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	record.settledFailedUnknown(t, failed)
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(folder+".aside", folder); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	payload, err := extid.NewPayload(now, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	interrupted := extid.NewInventoryID(payload).String()
	if err := os.Mkdir(filepath.Join(folder, interrupted), 0o700); err != nil {
		t.Fatal(err)
	}
	_, created, err := record.backend.Store.InsertPendingInventory(t.Context(), storage.PendingInventory{ID: payload, StorageID: record.workID(t), RequestedAt: now})
	if err != nil || !created {
		t.Fatalf("insert pending inventory = %t, %v", created, err)
	}
	if got := record.inventory(t, interrupted)["status"]; got != "interrupted" {
		t.Fatalf("another inventory settled as %v, want interrupted", got)
	}

	query := "/api/v1/inventories?storage=work&status=failed&status=completed&limit=1"
	status, first := record.serve(http.MethodGet, query, "")
	if status != http.StatusOK {
		t.Fatalf("first page status = %d, want 200", status)
	}
	checkInventoryParityPage(t, first, failed, true)
	status, second := record.serve(http.MethodGet, query+"&cursor="+first["next_cursor"].(string), "")
	if status != http.StatusOK {
		t.Fatalf("second page status = %d, want 200", status)
	}
	checkInventoryParityPage(t, second, completed, false)
}

func checkInventoryParityPage(t *testing.T, page map[string]any, want any, more bool) {
	t.Helper()
	items := page["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != want || page["total"] != 2.0 || (page["next_cursor"] != nil) != more {
		t.Fatalf("unexpected inventory page: %v", page)
	}
}

func TestInventoryReportsPublishingPhase(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	workspace := inventoryDetailsWorkspace(t, record)
	files := workspace.Files(id)
	owner, err := swathlist.CreateLock(files.OwnerPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })

	payload, err := extid.ParseInventoryID(id)
	if err != nil {
		t.Fatal(err)
	}
	started, err := record.backend.Store.StartInventoryAttempt(t.Context(), payload.Payload, 1, time.Now().UTC())
	if err != nil || !started {
		t.Fatalf("start attempt = %t, %v", started, err)
	}
	for _, state := range []string{"draining", "publishing", "done"} {
		writeInventorySample(t, files.Folder(), time.Now().UTC(), state, 7)
		item := record.inventory(t, id)
		progress, _ := item["progress"].(map[string]any)
		want := state
		if state == "done" {
			want = "finished"
		}
		if item["status"] != "running" || item["stage"] != nil || progress["phase"] != want || progress["entry_count"] != 40.0 {
			t.Errorf("sample %q returned status %v, stage %v, progress %v", state, item["status"], item["stage"], progress)
		}
	}
}

func TestInventoryReportsStoredBytes(t *testing.T) {
	record := newListerRecord(t)
	first := record.completedInventory(t)
	second := record.completedInventory(t)
	want := inventoryManifestBytes(t, first) + inventoryManifestBytes(t, second)

	status, imported := record.serve(http.MethodPost, "/api/v1/storage/work/inventories/import", importInventoryBody(t, oneFilesystemListing(t, record.work)))
	if status != http.StatusCreated {
		t.Fatalf("import status = %d", status)
	}
	external := imported["inventory"].(map[string]any)
	if stored, exists := external["stored_bytes"]; exists {
		t.Errorf("external stored_bytes = %v, want absent", stored)
	}

	status, page := record.serve(http.MethodGet, "/api/v1/inventories", "")
	if status != http.StatusOK {
		t.Fatalf("list status = %d", status)
	}
	var total int64
	for _, raw := range page["items"].([]any) {
		item := raw.(map[string]any)
		if size, ok := item["stored_bytes"].(float64); ok {
			total += int64(size)
		}
	}
	if total != want {
		t.Errorf("inventory footprint sum = %d, want %d", total, want)
	}
}

func TestInventoryStoredBytesMeasuresNamedPart(t *testing.T) {
	record := newListerRecord(t)
	item := record.completedInventory(t)
	id := item["id"].(string)
	want := inventoryManifestBytes(t, item)
	part := listingPart(t, item["location"].(string))

	file, err := os.OpenFile(part, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.Write([]byte{0})
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("grow part by one byte: write %v, close %v", writeErr, closeErr)
	}
	if got, present := record.inventory(t, id)["stored_bytes"]; !present || got != float64(want+1) {
		t.Errorf("grown part stored_bytes = %v, want %d", got, want+1)
	}

	if err := os.Remove(part); err != nil {
		t.Fatal(err)
	}
	if got, present := record.inventory(t, id)["stored_bytes"]; present {
		t.Errorf("missing part stored_bytes = %v, want absent", got)
	}
}

func TestInventoryStoredBytesRefusesLinkedPart(t *testing.T) {
	record := newListerRecord(t)
	item := record.completedInventory(t)
	inventoryManifestBytes(t, item)
	part := listingPart(t, item["location"].(string))
	parked := filepath.Join(t.TempDir(), filepath.Base(part))
	if err := os.Rename(part, parked); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, parked, part)
	if got, present := record.inventory(t, item["id"].(string))["stored_bytes"]; present {
		t.Errorf("linked part stored_bytes = %v, want absent", got)
	}
}

func TestInventoryStoredBytesRefusesLinkedManifest(t *testing.T) {
	record := newListerRecord(t)
	item := record.completedInventory(t)
	if _, known := item["stored_bytes"]; !known {
		t.Fatal("completed inventory has no measured footprint")
	}

	manifest := filepath.Join(item["location"].(string), "manifest.json")
	parked := filepath.Join(t.TempDir(), "manifest.json")
	content, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parked, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, parked, manifest)
	if size, exists := record.inventory(t, item["id"].(string))["stored_bytes"]; exists {
		t.Errorf("linked manifest stored_bytes = %v, want absent", size)
	}
}

func inventoryManifestBytes(t *testing.T, item map[string]any) int64 {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(item["location"].(string), "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Parts []struct {
			Bytes int64 `json:"bytes"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(content, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Parts) == 0 {
		t.Fatal("manifest has no parts")
	}
	want := int64(len(content))
	for _, part := range manifest.Parts {
		want += part.Bytes
	}
	if got := item["stored_bytes"]; got != float64(want) {
		t.Errorf("stored_bytes = %v, want %d", got, want)
	}
	return want
}

func TestInventoryReportsArtifactAvailability(t *testing.T) {
	record := newListerRecord(t)
	status, answer := record.serve(http.MethodPost, "/api/v1/storage/work/inventories/import", importInventoryBody(t, oneFilesystemListing(t, record.work)))
	if status != http.StatusCreated {
		t.Fatalf("import status = %d", status)
	}
	imported := answer["inventory"].(map[string]any)
	id := imported["id"].(string)
	shown := record.inventory(t, id)
	for name, item := range map[string]map[string]any{"import": imported, "get": shown} {
		result := item["result"].(map[string]any)
		if result["artifact_state"] != "available" {
			t.Errorf("%s artifact_state = %v, want available", name, result["artifact_state"])
		}
	}

	payload, err := extid.ParseInventoryID(id)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, state := range []string{"archived", "deleted"} {
		if _, err := db.ExecContext(t.Context(), "UPDATE inventories SET artifact_state = ? WHERE id = ?", state, payload.Payload[:]); err != nil {
			t.Fatal(err)
		}
		result := record.inventory(t, id)["result"].(map[string]any)
		if result["artifact_state"] != state {
			t.Errorf("get artifact_state = %v, want %s", result["artifact_state"], state)
		}
	}
}

func TestDeleteInventoryPreservesArtifactAvailability(t *testing.T) {
	record := newListerRecord(t)
	status, answer := record.serve(http.MethodPost, "/api/v1/storage/work/inventories/import", importInventoryBody(t, oneFilesystemListing(t, record.work)))
	if status != http.StatusCreated {
		t.Fatalf("import status = %d", status)
	}
	id := answer["inventory"].(map[string]any)["id"].(string)
	shown := record.inventory(t, id)["result"].(map[string]any)
	if shown["artifact_state"] != "available" {
		t.Fatalf("get artifact_state = %v, want available", shown["artifact_state"])
	}

	status, deleted := record.serve(http.MethodDelete, "/api/v1/inventories/"+id, "")
	if status != http.StatusOK {
		t.Fatalf("delete status = %d", status)
	}
	result := deleted["result"].(map[string]any)
	if result["artifact_state"] != "available" {
		t.Errorf("delete artifact_state = %v, want available", result["artifact_state"])
	}
}

func importInventoryBody(t *testing.T, location string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"location": location, "use": false})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// listingPart is the path of the one part of the listing at location.
func listingPart(t *testing.T, location string) string {
	t.Helper()
	opened, err := openDataset(t.Context(), location, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	parts := opened.dataset.Metadata().Manifest.Parts
	if len(parts) != 1 {
		t.Fatalf("listing has %d parts, want one", len(parts))
	}
	return filepath.Join(location, parts[0].File.Path)
}
