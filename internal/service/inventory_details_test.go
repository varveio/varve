// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/testtemp"
)

func TestInventoryShowsPendingStageAndSupervision(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	workspace := inventoryDetailsWorkspace(t, record)
	ownership, err := workspace.CreateOwnership(workspace.Files(id))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ownership.Release() })

	item := record.inventory(t, id)
	if item["status"] != "pending" || item["stage"] != "requested" {
		t.Errorf("pending stage = %v, status = %v", item["stage"], item["status"])
	}
	if item["supervised"] != true {
		t.Errorf("pending supervised = %v, want true", item["supervised"])
	}
}

// TestInventoryReportsStartingStage checks that HTTP responses report a pending
// request, a pending start with no start time, and cancellation with no stage.
func TestInventoryReportsStartingStage(t *testing.T) {
	record := newListerRecord(t)
	store := heldInventoryStart{
		InventoryListStore: record.backend.Store,
		entered:            make(chan struct{}),
		release:            make(chan struct{}),
	}
	record.withListerOver(t, store)
	t.Cleanup(func() { close(store.release) })

	status, receipt := record.create(t, "")
	item, _ := receipt["inventory"].(map[string]any)
	id, _ := item["id"].(string)
	if status != http.StatusCreated || receipt["created"] != true || id == "" ||
		item["status"] != "pending" || item["stage"] != "requested" {
		t.Fatalf("create inventory = %d %v, want a pending request", status, receipt)
	}
	select {
	case <-store.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("inventory did not reach the start boundary")
	}

	item = record.inventory(t, id)
	if item["status"] != "pending" || item["stage"] != "starting" || item["attempt_started_at"] != nil {
		t.Errorf("held inventory status/stage/start = %v/%v/%v, want pending/starting/null",
			item["status"], item["stage"], item["attempt_started_at"])
	}

	status, answer := record.attempt(t, id, "cancel")
	item = inventoryFromChange(t, status, answer, true)
	if item["status"] != "cancelling" || item["stage"] != nil {
		t.Errorf("cancel starting inventory = %d %v, want cancelling with no stage", status, item)
	}
}

type heldInventoryStart struct {
	storage.InventoryListStore
	entered chan struct{}
	release chan struct{}
}

func (store heldInventoryStart) StartInventoryAttempt(ctx context.Context, id extid.Payload, attempt int64, at time.Time) (bool, error) {
	close(store.entered)
	<-store.release
	return store.InventoryListStore.StartInventoryAttempt(ctx, id, attempt, at)
}

func TestInventoryShowsUnsupervisedProgress(t *testing.T) {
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
	now := time.Now().UTC()
	started, err := record.backend.Store.StartInventoryAttempt(t.Context(), payload.Payload, 1, now)
	if err != nil || !started {
		t.Fatalf("start attempt = %t, %v", started, err)
	}
	for _, sample := range []struct {
		state    string
		phase    any
		retained any
	}{
		{state: "draining", phase: "draining", retained: 0.0},
		{state: "done", phase: "finished", retained: 7.0},
		{state: "provider-secret"},
	} {
		writeInventorySample(t, files.Folder(), now, sample.state, sample.retained)
		item := record.inventory(t, id)
		progress, _ := item["progress"].(map[string]any)
		if item["supervised"] != false || item["stage"] != nil {
			t.Errorf("running inventory = %v", item)
		}
		if progress["phase"] != sample.phase || progress["entry_count"] != 40.0 {
			t.Errorf("progress with state %q = %v, want phase %v and count 40", sample.state, progress, sample.phase)
		}
		if progress["retained_entry_count"] != sample.retained {
			t.Errorf("retained_entry_count with state %q = %v, want %v", sample.state, progress["retained_entry_count"], sample.retained)
		}
	}

	if runtime.GOOS != "windows" {
		testtemp.Symlink(t, files.OwnerPath(), files.SupervisorPath())
		item := record.inventory(t, id)
		if item["supervised"] != nil {
			t.Errorf("supervised through a symlink = %v, want unknown", item["supervised"])
		}
	}
}

func TestInterruptedInventoryListsWhatResumeWouldDo(t *testing.T) {
	for _, test := range []struct {
		name string
		file string
		want string
	}{
		{name: "empty", want: "not_started"},
		{name: "checkpoint", file: ".swath/journal", want: "checkpoint_available"},
		{name: "unfinished", file: ".swath/progress.json", want: "restart_required"},
		{name: "missing", want: "workspace_missing"},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newListerRecord(t)
			id := record.recordOrphan(t)
			workspace := inventoryDetailsWorkspace(t, record)
			folder := workspace.Files(id).Folder()
			if test.file != "" {
				writeInventoryDetailFile(t, filepath.Join(folder, test.file), nil)
			}
			if item := record.inventory(t, id); item["status"] != "interrupted" || item["interruption_reason"] != "process_lost" {
				t.Fatalf("settled inventory = %v", item)
			}
			if test.name == "missing" {
				if err := os.Remove(folder); err != nil {
					t.Fatal(err)
				}
			}
			status, page := record.serve(http.MethodGet, "/api/v1/inventories?status=interrupted", "")
			items, _ := page["items"].([]any)
			if status != http.StatusOK || len(items) != 1 {
				t.Fatalf("list interrupted = %d %v", status, page)
			}
			item := items[0].(map[string]any)
			if item["id"] != id || item["resume_reason"] != test.want || item["supervised"] != nil || item["resumable"] != (test.name != "missing") {
				t.Fatalf("interrupted inventory = %v, want resume_reason %q", item, test.want)
			}
		})
	}
}

func inventoryDetailsWorkspace(t *testing.T, record *listerRecord) *swathlist.Workspace {
	t.Helper()
	workspace, err := swathlist.InspectWorkspace(string(record.home), inventoriesDirectoryName, record.workID(t).String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = workspace.Close() })
	return workspace
}

func writeInventorySample(t *testing.T, folder string, asOf time.Time, phase string, retained any) {
	t.Helper()
	sample := map[string]any{
		"attempt_id": "a1", "state": phase, "rows_fetched": 40, "object_bytes": 123, "as_of": asOf,
	}
	if retained != nil {
		sample["rows_retained"] = retained
	}
	content, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	writeInventoryDetailFile(t, filepath.Join(folder, ".swath", "progress.json"), content)
}

func writeInventoryDetailFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStorageShowsAttachedInventoryReceipt(t *testing.T) {
	record, id := importedAt(t, t.TempDir())
	status, inventory := record.call(t, http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusOK {
		t.Fatalf("getInventory = %d %v", status, inventory)
	}

	status, patched := record.patchStorage(t, "work", `{"inventory_id":"`+id+`"}`)
	if status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, patched)
	}
	status, got := record.call(t, http.MethodGet, "/api/v1/storage/work", "")
	if status != http.StatusOK {
		t.Fatalf("getStorage = %d %v", status, got)
	}
	status, page := record.call(t, http.MethodGet, "/api/v1/storage", "")
	items, _ := page["items"].([]any)
	if status != http.StatusOK || len(items) != 1 {
		t.Fatalf("listStorage = %d %v", status, page)
	}

	receipt, _ := patched["inventory_use"].(map[string]any)
	result := inventory["result"].(map[string]any)
	if receipt["location"] != inventory["location"] || receipt["manifest_digest"] != result["manifest_digest"] {
		t.Errorf("inventory_use = %v, want location %v and digest %v", receipt, inventory["location"], result["manifest_digest"])
	}
	publication, _ := receipt["published_at"].(string)
	published, publishedErr := time.Parse(time.RFC3339Nano, publication)
	attachment, _ := receipt["put_in_use_at"].(string)
	attached, attachedErr := time.Parse(time.RFC3339Nano, attachment)
	if publishedErr != nil || attachedErr != nil || !attached.After(published) {
		t.Errorf("inventory_use = %v, want publication before attachment", receipt)
	}
	if _, exists := receipt["inventory_id"]; exists {
		t.Errorf("inventory_use repeats inventory_id: %v", receipt)
	}
	for _, item := range []map[string]any{patched, got, items[0].(map[string]any)} {
		if item["inventory_id"] != id || !reflect.DeepEqual(item["inventory_use"], patched["inventory_use"]) {
			t.Errorf("storage = %v, want inventory_id %s and the same receipt as PATCH", item, id)
		}
	}

	status, cleared := record.patchStorage(t, "work", `{"inventory_id":null}`)
	if status != http.StatusOK || cleared["inventory_id"] != nil || cleared["inventory_use"] != nil {
		t.Errorf("clear inventory = %d %v", status, cleared)
	}
}
