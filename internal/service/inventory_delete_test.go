// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"database/sql"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// noteName is a person's file in an inventory's folder: not one the
// lister wrote.
const noteName = "a-note-of-mine.txt"

// completedListing lists work as a new inventory and waits until it
// completes, which puts it in use. It returns the inventory's ID and its
// folder.
func (record *listerRecord) completedListing(t *testing.T) (string, string) {
	t.Helper()
	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := answer["inventory"].(map[string]any)["id"].(string)
	ended := record.waitFor(t, id, "completed", "failed", "interrupted", "cancelled")
	if ended["status"] != "completed" || ended["in_use"] != true {
		t.Fatalf("ended = %v", ended)
	}
	return id, ended["location"].(string)
}

// inventoryFiles is every entry but a folder under the home's inventories
// folder, relative to it.
func (record *listerRecord) inventoryFiles(t *testing.T) []string {
	t.Helper()
	return filesUnder(t, record.home.InventoriesDirectory())
}

// filesUnder is every entry but a folder under root, relative to it. It
// follows no symbolic link below root.
func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			relative, _ := filepath.Rel(root, path)
			files = append(files, filepath.ToSlash(relative))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)
	return files
}

// writeNote puts a person's note in the inventory's folder.
func writeNote(t *testing.T, folder string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(folder, noteName), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// filesOf is the files of the inventory id among files: those in its
// folder and those beside it named for it.
func filesOf(files []string, id string) []string {
	var of []string
	for _, file := range files {
		if strings.Contains(file, "/"+id) {
			of = append(of, file)
		}
	}
	return of
}

// wantRefused checks a refusal of code with status 409.
func wantRefused(t *testing.T, what string, status int, answer map[string]any, code string) {
	t.Helper()
	failure, _ := answer["error"].(map[string]any)
	if status != http.StatusConflict || failure["code"] != code {
		t.Fatalf("%s = %d %v, want 409 %s", what, status, answer, code)
	}
}

// TestDeleteInventoryRemovesTheListersFilesOnly deletes, through the
// production backend, a completed managed inventory: refused with
// INVENTORY_IN_USE while it is in use, with its row and files kept; once
// another is in use, its row and the registration of its folder go, and
// so does every file the lister wrote for it, but not a person's note in
// its folder, nor the files of the other inventory.
func TestDeleteInventoryRemovesTheListersFilesOnly(t *testing.T) {
	record := newListerRecord(t)
	first, folder := record.completedListing(t)
	writeNote(t, folder)
	before := record.inventoryFiles(t)
	if len(filesOf(before, first)) < 4 {
		t.Fatalf("the listing wrote only %q", before)
	}

	status, answer := record.serve(http.MethodDelete, "/api/v1/inventories/"+first, "")
	wantRefused(t, "deleteInventory of the one in use", status, answer, "INVENTORY_IN_USE")
	record.inventory(t, first)
	if got := record.inventoryFiles(t); !slices.Equal(got, before) {
		t.Fatalf("files after the refusal = %q, want %q", got, before)
	}

	second, _ := record.completedListing(t)
	secondFiles := filesOf(record.inventoryFiles(t), second)
	status, answer = record.serve(http.MethodDelete, "/api/v1/inventories/"+first, "")
	if status != http.StatusOK || answer["id"] != first || answer["status"] != "completed" || answer["in_use"] != false {
		t.Fatalf("deleteInventory = %d %v", status, answer)
	}

	if status, answer := record.serve(http.MethodGet, "/api/v1/inventories/"+first, ""); status != http.StatusNotFound {
		t.Fatalf("getInventory of the deleted = %d %v", status, answer)
	}
	storageID := answer["storage_id"].(string)
	registered := "home/inventories/" + storageID + "/" + first
	if status, answer := record.serve(http.MethodGet, "/api/v1/storage/work/path?path="+registered, ""); status != http.StatusNotFound {
		t.Fatalf("the deleted inventory's folder is still registered: %d %v", status, answer)
	}
	left := record.inventoryFiles(t)
	if got, want := filesOf(left, first), []string{storageID + "/" + first + "/" + noteName}; !slices.Equal(got, want) {
		t.Fatalf("files of the deleted inventory = %q, want %q", got, want)
	}
	if got := filesOf(left, second); !slices.Equal(got, secondFiles) {
		t.Fatalf("files of the other inventory = %q, want %q", got, secondFiles)
	}
}

// TestDeleteInventoryRefusesARunningListing deletes, through the
// production backend, an inventory whose listing runs: INVENTORY_ACTIVE,
// and its row and files stay.
func TestDeleteInventoryRefusesARunningListing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hanging lister stops on SIGTERM, which Windows does not send")
	}
	t.Setenv(hangingListerVariable, "1")
	record := newListerRecord(t)

	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := answer["inventory"].(map[string]any)["id"].(string)
	record.waitFor(t, id, "running")
	before := record.inventoryFiles(t)
	if len(filesOf(before, id)) == 0 {
		t.Fatalf("the listing wrote nothing: %q", before)
	}

	status, answer = record.serve(http.MethodDelete, "/api/v1/inventories/"+id, "")
	wantRefused(t, "deleteInventory of a running listing", status, answer, "INVENTORY_ACTIVE")
	if got := record.inventory(t, id); got["status"] != "running" {
		t.Fatalf("the refused inventory = %v", got)
	}
	if got := record.inventoryFiles(t); !slices.Equal(got, before) {
		t.Fatalf("files after the refusal = %q, want %q", got, before)
	}
}

// TestDeleteStorageWithForceRemovesItsListingFiles removes, through the
// production backend and with force, a Filesystem with a completed
// managed inventory: every file the lister wrote for it goes, a person's
// note in its folder stays with the folders above it, and without a note
// the storage's own folder goes too.
func TestDeleteStorageWithForceRemovesItsListingFiles(t *testing.T) {
	for _, note := range []bool{true, false} {
		record := newListerRecord(t)
		id, folder := record.completedListing(t)
		if note {
			writeNote(t, folder)
		}
		storageID := filepath.Base(filepath.Dir(folder))

		status, answer := record.serve(http.MethodDelete, "/api/v1/storage/work?force=true", "")
		if status != http.StatusOK || answer["inventory_count"] != 1.0 {
			t.Fatalf("note %v: deleteStorage = %d %v", note, status, answer)
		}

		var want []string
		if note {
			want = []string{storageID + "/" + id + "/" + noteName}
		}
		if got := record.inventoryFiles(t); !slices.Equal(got, want) {
			t.Fatalf("note %v: files left = %q, want %q", note, got, want)
		}
		_, err := os.Lstat(filepath.Join(record.home.InventoriesDirectory(), storageID))
		if note == os.IsNotExist(err) {
			t.Fatalf("note %v: the storage's folder: %v", note, err)
		}
	}
}

// TestRemovalsSettleAListingNoProcessCarries deletes an inventory pending
// with no process carrying it, and removes its storage with force: each
// settles it first, so neither is refused as INVENTORY_ACTIVE.
func TestRemovalsSettleAListingNoProcessCarries(t *testing.T) {
	for _, removal := range []string{"deleteInventory", "deleteStorage"} {
		t.Run(removal, func(t *testing.T) {
			record := newListerRecord(t)
			id := record.recordOrphan(t)

			target := "/api/v1/inventories/" + id
			if removal == "deleteStorage" {
				target = "/api/v1/storage/work?force=true"
			}
			if status, answer := record.serve(http.MethodDelete, target, ""); status != http.StatusOK {
				t.Fatalf("%s = %d %v", removal, status, answer)
			}
			if status, answer := record.serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusNotFound {
				t.Fatalf("getInventory after %s = %d %v", removal, status, answer)
			}
		})
	}
}

// TestDeleteInventoryAnswersItResumable deletes, through the production
// backend, a listing no process carries, whose folder is there: settled
// first, it is answered as it was just before, interrupted and resumable,
// though its folder is removed after.
func TestDeleteInventoryAnswersItResumable(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)

	status, answer := record.serve(http.MethodDelete, "/api/v1/inventories/"+id, "")
	if status != http.StatusOK || answer["status"] != "interrupted" || answer["resumable"] != true {
		t.Fatalf("deleteInventory = %d %v, want interrupted and resumable", status, answer)
	}
	if _, err := os.Lstat(filepath.Join(record.home.InventoriesDirectory(), answer["storage_id"].(string), id)); !os.IsNotExist(err) {
		t.Fatalf("the deleted inventory's folder: %v", err)
	}
}

// TestRemovalsThroughASymlinkedHome removes, through the production
// backend, what completed listings wrote under a home reached through a
// symbolic link in an ancestor: deleteInventory removes the lister's files
// of the inventory, and deleteStorage with force the rest and the
// storage's folder, while a symbolic link below the home, in the storage
// folder's place, is left with what is behind it.
func TestRemovalsThroughASymlinkedHome(t *testing.T) {
	for _, linkBelow := range []bool{false, true} {
		work := newListingWork(t)
		link := filepath.Join(t.TempDir(), "link")
		testtemp.DirectoryLink(t, work, link)
		record := openListerRecord(t, Home(filepath.Join(link, "home")), work)
		first, folder := record.completedListing(t)
		record.completedListing(t)
		storageFolder := filepath.Dir(folder)

		moved := filepath.Join(t.TempDir(), "moved")
		var behind []string
		if linkBelow {
			// Windows cannot move the folder while the record holds listing files open.
			if runtime.GOOS == "windows" {
				if err := record.closeRecord(); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Rename(storageFolder, moved); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS == "windows" {
				t.Log("renamed the populated inventory folder after closing the record")
			}
			testtemp.DirectoryLink(t, moved, storageFolder)
			if runtime.GOOS == "windows" {
				record = openListerRecord(t, record.home, work)
			}
			behind = filesUnder(t, moved)
			if !slices.Contains(behind, first+"/manifest.json") {
				t.Fatalf("nothing of the first inventory behind the link: %q", behind)
			}
		}

		if status, answer := record.serve(http.MethodDelete, "/api/v1/inventories/"+first, ""); status != http.StatusOK {
			t.Fatalf("link below %v: deleteInventory = %d %v", linkBelow, status, answer)
		}
		if got := filesOf(record.inventoryFiles(t), first); !linkBelow && len(got) != 0 {
			t.Fatalf("files of the deleted inventory = %q", got)
		}
		if status, answer := record.serve(http.MethodDelete, "/api/v1/storage/work?force=true", ""); status != http.StatusOK {
			t.Fatalf("link below %v: deleteStorage = %d %v", linkBelow, status, answer)
		}

		if !linkBelow {
			_, err := os.Lstat(storageFolder)
			if got := record.inventoryFiles(t); len(got) != 0 || !os.IsNotExist(err) {
				t.Fatalf("files left = %q, the storage's folder: %v", got, err)
			}
			continue
		}
		// Readlink checks both Unix symlinks and the Windows junction fixture.
		if target, err := os.Readlink(storageFolder); err != nil || target != moved {
			t.Fatalf("the link below the home: %q, %v, want %q", target, err, moved)
		}
		if got := filesUnder(t, moved); !slices.Equal(got, behind) {
			t.Fatalf("files behind the link = %q, want %q", got, behind)
		}
	}
}

// TestRemovalsSettleOnlyTheirTarget lists work twice, leaves a listing no
// process carries on the Filesystem other, then deletes an inventory that
// is missing, one of work refused and one deleted, and removes work
// refused without force, a storage that is missing, and work with force:
// none of them settles the listing of other, which stays pending.
func TestRemovalsSettleOnlyTheirTarget(t *testing.T) {
	record := newListerRecord(t)
	deletable, _ := record.completedListing(t)
	inUse, _ := record.completedListing(t)
	other := t.TempDir()
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "other", "kind": "filesystem", "settings": {"path": `+jsonFilesystemPath(other)+`}}`); status != http.StatusCreated {
		t.Fatalf("add other: %d %v", status, added)
	}
	orphan := record.recordOrphanOf(t, "other")
	missing := extid.NewInventoryID(extid.Payload{0xff}).String()

	for _, removal := range []struct {
		target string
		status int
	}{
		{"/api/v1/inventories/" + missing, http.StatusNotFound},
		{"/api/v1/inventories/" + inUse, http.StatusConflict},
		{"/api/v1/inventories/" + deletable, http.StatusOK},
		{"/api/v1/storage/work", http.StatusConflict},
		{"/api/v1/storage/missing?force=true", http.StatusNotFound},
		{"/api/v1/storage/work?force=true", http.StatusOK},
	} {
		if status, answer := record.serve(http.MethodDelete, removal.target, ""); status != removal.status {
			t.Fatalf("DELETE %s = %d %v, want %d", removal.target, status, answer, removal.status)
		}
		left, err := record.backend.Store.GetInventoryRecord(t.Context(), orphan)
		if err != nil || left.Status != storage.InventoryPending {
			t.Fatalf("after DELETE %s, the listing of other = %+v, %v; want pending", removal.target, left, err)
		}
	}
}

// TestDeleteStorageReadsNoOtherStoragesListing removes work with force,
// through the production backend, while the Filesystem other has a
// pending listing whose row cannot be read, its request time being no
// time: work goes with its inventory, and the row of other stays as it
// was.
func TestDeleteStorageReadsNoOtherStoragesListing(t *testing.T) {
	record := newListerRecord(t)
	record.completedListing(t)
	other := t.TempDir()
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "other", "kind": "filesystem", "settings": {"path": `+jsonFilesystemPath(other)+`}}`); status != http.StatusCreated {
		t.Fatalf("add other: %d %v", status, added)
	}
	orphan := record.recordOrphanOf(t, "other")

	db, err := sql.Open("sqlite", record.home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), `UPDATE inventories SET requested_at = 'no time' WHERE id = ?`, orphan[:]); err != nil {
		t.Fatal(err)
	}

	status, answer := record.serve(http.MethodDelete, "/api/v1/storage/work?force=true", "")
	if status != http.StatusOK || answer["inventory_count"] != 1.0 {
		t.Fatalf("deleteStorage = %d %v", status, answer)
	}
	if status, answer := record.serve(http.MethodGet, "/api/v1/storage/work", ""); status != http.StatusNotFound {
		t.Fatalf("getStorage of the removed = %d %v", status, answer)
	}
	if got := record.inventoryFiles(t); len(got) != 0 {
		t.Fatalf("files left = %q", got)
	}

	var left, requestedAt string
	if err := db.QueryRowContext(t.Context(), `SELECT status, requested_at FROM inventories WHERE id = ?`, orphan[:]).Scan(&left, &requestedAt); err != nil {
		t.Fatal(err)
	}
	if left != "pending" || requestedAt != "no time" {
		t.Fatalf("the listing of other = %s at %q, want pending at %q", left, requestedAt, "no time")
	}
}

// newListingWork is a new folder for the Filesystem work, which holds a
// file of 6 bytes.
func newListingWork(t *testing.T) string {
	t.Helper()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "a.txt"), make([]byte, 6), 0o644); err != nil {
		t.Fatal(err)
	}
	return work
}

// recordOrphanOf records a pending inventory of the storage slug names,
// with its folder and no lock, as recordOrphan does for work, and returns
// its ID.
func (record *listerRecord) recordOrphanOf(t *testing.T, slug string) extid.Payload {
	t.Helper()
	_, answer := record.serve(http.MethodGet, "/api/v1/storage/"+slug, "")
	storageID, err := extid.ParseStorageID(answer["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	id := extid.Payload{0xee, 1}
	folder := filepath.Join(record.home.InventoriesDirectory(), storageID.String(), extid.NewInventoryID(id).String())
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}

	_, created, err := record.backend.Store.InsertPendingInventory(t.Context(), storage.PendingInventory{ID: id, StorageID: storageID, RequestedAt: time.Now()})
	if err != nil || !created {
		t.Fatalf("record the orphan: %v, %v", created, err)
	}
	return id
}
