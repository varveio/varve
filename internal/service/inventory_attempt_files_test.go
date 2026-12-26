// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// TestAResumeWithNoCheckpointListsAnewOverWhatTheRunLeft resumes an
// inventory whose process ended after swath had begun its output and
// before it wrote a journal: the attempt lists the storage from the
// beginning in the same folder, under the same ID, and what swath left
// unfinished does not stop it; a file beside the folder stays.
func TestAResumeWithNoCheckpointListsAnewOverWhatTheRunLeft(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	storageID := record.Inventory(t, id)["storage_id"].(string)
	storageFolder := filepath.Join(record.home.InventoriesDirectory(), storageID)
	folder := filepath.Join(storageFolder, id)
	for _, made := range []string{"data", ".swath/parts"} {
		if err := os.MkdirAll(filepath.Join(folder, made), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, written := range []string{".swath/lock", ".swath/progress.json", "data/part-00000.parquet", filepath.Join("..", "notes.txt")} {
		if err := os.WriteFile(filepath.Join(folder, written), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if interrupted := record.Inventory(t, id); interrupted["status"] != "interrupted" || interrupted["resumable"] != true {
		t.Fatalf("the orphan reads %v", interrupted)
	}

	status, answer := record.attempt(t, id, "resume")
	resumed := inventoryFromChange(t, status, answer, true)
	if resumed["id"] != id || resumed["attempt"] != 2.0 {
		t.Fatalf("resumeInventory = %d %v", status, resumed)
	}
	ended := record.WaitFor(t, id, "completed", "failed", "interrupted", "canceled")
	if ended["status"] != "completed" || ended["location"] != folder {
		t.Fatalf("the resumed listing reads %v", ended)
	}
	if _, err := os.Stat(filepath.Join(storageFolder, "notes.txt")); err != nil {
		t.Fatalf("the file beside the inventory's folder: %v", err)
	}
}

// TestAReadOnlyRecordSettlesAListingNoProcessCarries reads, through the
// record OpenReadBackend opens as `varve inventory show` does, an
// inventory whose process ended before it began: the read settles it and
// answers it interrupted, and the folder of the inventory, which that
// settlement registers, has its first observation in the record once it
// is closed and opened again. A home with no record still answers none.
func TestAReadOnlyRecordSettlesAListingNoProcessCarries(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}

	backend, closeRead, err := OpenReadBackendWith(t.Context(), record.home, "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRead() })
	serve := wiredServer(t, backend)
	status, settled := serve(http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusOK || settled["status"] != "interrupted" {
		t.Fatalf("getInventory through the read-only record = %d %v", status, settled)
	}
	if err := closeRead(); err != nil {
		t.Fatal(err)
	}
	reopened := openListerRecord(t, record.home, record.work)
	folder := "home/inventories/" + settled["storage_id"].(string) + "/" + id
	status, path := reopened.serve(http.MethodGet, "/api/v1/storage/work/path?path="+folder, "")
	if observation, _ := path["observation"].(map[string]any); status != http.StatusOK || observation["source"] != "live" {
		t.Fatalf("getPath %s after the read settled = %d %v, want a first observation", folder, status, path)
	}

	missing := Home(filepath.Join(t.TempDir(), "home"))
	empty, closeEmpty, err := OpenReadBackendWith(t.Context(), missing, "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeEmpty() })
	if status, answer := wiredServer(t, empty)(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusNotFound {
		t.Fatalf("getInventory in a home with no record = %d %v", status, answer)
	}
	if _, err := os.Stat(string(missing)); !os.IsNotExist(err) {
		t.Fatalf("a read made the missing home: %v", err)
	}
}

// writeRunFiles writes the files named, relative to the run folder of the
// inventory id of record, making their folders.
func (record *listerRecord) writeRunFiles(t *testing.T, id string, names ...string) string {
	t.Helper()
	storageID := record.Inventory(t, id)["storage_id"].(string)
	folder := filepath.Join(record.home.InventoriesDirectory(), storageID, id)
	for _, name := range names {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(folder, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return folder
}

// requireFiles fails unless every file named is in folder.
func requireFiles(t *testing.T, folder string, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// TestARefusedResumeRemovesNothing resumes, while another listing of its
// storage runs, an inventory whose process ended before swath wrote a
// journal: the resume is refused, and what its folder holds stays.
func TestARefusedResumeRemovesNothing(t *testing.T) {
	skipWithoutSIGTERM(t)
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	left := []string{".swath/progress.json", "data/part-00000.parquet"}
	folder := record.writeRunFiles(t, id, left...)
	if interrupted := record.Inventory(t, id); interrupted["status"] != "interrupted" {
		t.Fatalf("the orphan reads %v", interrupted)
	}
	t.Setenv(hangingListerVariable, "1")
	record.startListing(t)

	status, answer := record.attempt(t, id, "resume")
	swathtest.WantError(t, "resumeInventory while the storage is listed", status, answer, http.StatusConflict, "INVENTORY_ACTIVE", nil)
	requireFiles(t, folder, left...)
}

// TestAResumeKeepsAFileTheListerDidNotWrite resumes an inventory whose
// process ended before swath wrote a journal, and whose folder holds a file
// another program put there beside what swath left: listing anew would
// need that file removed, so the attempt is not started and the folder
// keeps everything it held.
func TestAResumeKeepsAFileTheListerDidNotWrite(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	left := []string{"notes.txt", "data/part-00000.parquet"}
	folder := record.writeRunFiles(t, id, left...)
	if interrupted := record.Inventory(t, id); interrupted["status"] != "interrupted" {
		t.Fatalf("the orphan reads %v", interrupted)
	}

	if status, resumed := record.attempt(t, id, "resume"); status != http.StatusOK {
		t.Fatalf("resumeInventory = %d %v", status, resumed)
	}
	if ended := record.WaitFor(t, id, "completed", "failed", "interrupted", "canceled"); ended["status"] != "failed" {
		t.Fatalf("the resumed listing reads %v", ended)
	}
	requireFiles(t, folder, left...)
}

// TestAResumeKeepsASymbolicLinkAtAPartName resumes an inventory whose
// process ended before swath wrote a journal, and whose folder holds a
// symbolic link where swath writes a part: swath writes no link, so the
// attempt is not started, and the link and the file it points to stay.
func TestAResumeKeepsASymbolicLinkAtAPartName(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	folder := record.writeRunFiles(t, id, ".swath/progress.json")
	target := filepath.Join(t.TempDir(), "kept.parquet")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(folder, "data", "part-00000.parquet")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, target, link)
	if interrupted := record.Inventory(t, id); interrupted["status"] != "interrupted" {
		t.Fatalf("the orphan reads %v", interrupted)
	}

	if status, resumed := record.attempt(t, id, "resume"); status != http.StatusOK {
		t.Fatalf("resumeInventory = %d %v", status, resumed)
	}
	if ended := record.WaitFor(t, id, "completed", "failed", "interrupted", "canceled"); ended["status"] != "failed" {
		t.Fatalf("the resumed listing reads %v", ended)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link at the part's name: %v %v", info, err)
	}
	requireFiles(t, filepath.Dir(target), filepath.Base(target))
}
