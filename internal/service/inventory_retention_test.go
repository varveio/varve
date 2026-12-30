// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// closeLister stops the record's lister and waits until every listing it
// carried has settled and what that settlement left to do after its
// commit is done.
func (record *listerRecord) closeLister(t *testing.T) {
	t.Helper()
	record.CloseLister(t)
}

// waitUntilSettlementFails asks updateStorage to put the inventory id in
// use, a write that settles it first, until it answers other than that the
// inventory is not completed: the listing has ended, no process carries it
// any more, and the write's own settlement of it failed. An inventory put
// in use fails the test: its settlement was never held.
func (record *listerRecord) waitUntilSettlementFails(t *testing.T, id string) (int, map[string]any) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+id+`"}`)
		switch {
		case status == http.StatusOK:
			t.Fatalf("the inventory was put in use despite the hold: %v", answer)
		case status != http.StatusConflict:
			return status, answer
		case time.Now().After(deadline):
			t.Fatalf("the inventory is still not completed: %v", answer)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestASettledListingDropsTheOlderManagedListings lists work three times
// through the production backend. When the third is put in use, the
// storage keeps it and the second, which it took out of use; the first's
// row and the registration of its folder go in the settling transaction,
// and every file stays when Swath refuses disk cleanup.
func TestASettledListingDropsTheOlderManagedListings(t *testing.T) {
	record := newListerRecord(t)
	first, firstFolder := record.CompletedListing(t)
	second, _ := record.CompletedListing(t)
	storageID := record.Inventory(t, first)["storage_id"].(string)

	writeNote(t, firstFolder)
	outside := filepath.Join(t.TempDir(), "data")
	if err := os.Rename(filepath.Join(firstFolder, "data"), outside); err != nil {
		t.Fatal(err)
	}
	// A symlink replacing the entire data directory stops cleanup.
	testtemp.DirectoryLink(t, outside, filepath.Join(firstFolder, "data"))
	behindLink := swathtest.FilesUnder(t, outside)
	if len(behindLink) == 0 {
		t.Fatal("the listing wrote nothing in its data folder")
	}
	before := record.inventoryFiles(t)
	firstFiles := swathtest.FilesOf(before, first)
	secondFiles := swathtest.FilesOf(before, second)

	third, _ := record.CompletedListing(t)
	record.closeLister(t)

	if got, want := record.ManagedIDs(t), []string{third, second}; !slices.Equal(got, want) {
		t.Fatalf("inventories = %q, want %q", got, want)
	}
	record.WantDropped(t, storageID, first)
	left := record.inventoryFiles(t)
	if got := swathtest.FilesOf(left, first); !slices.Equal(got, firstFiles) {
		t.Fatalf("files of the dropped inventory = %q, want %q", got, firstFiles)
	}
	if got := swathtest.FilesUnder(t, outside); !slices.Equal(got, behindLink) {
		t.Fatalf("behind the link = %q, want %q", got, behindLink)
	}
	if got := swathtest.FilesOf(left, second); !slices.Equal(got, secondFiles) {
		t.Fatalf("files of the kept inventory = %q, want %q", got, secondFiles)
	}
	if len(swathtest.FilesOf(left, third)) == 0 {
		t.Fatalf("the inventory in use has no files: %q", left)
	}
}

// TestColdAdmissionMissingPartHidesStorageError checks the public refusal
// when the inventory is still in use but one part is missing: a listing
// that cannot be read (Storage.inventory_id), with a fixed message that
// carries nothing of the storage's error.
func TestColdAdmissionMissingPartHidesStorageError(t *testing.T) {
	record := newListerRecord(t)
	id, folder := record.CompletedListing(t)
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}

	const part = "part-00000.parquet"
	if err := os.Remove(filepath.Join(folder, "data", part)); err != nil {
		t.Fatal(err)
	}
	record = openListerRecord(t, record.home, record.work)
	if inventory := record.Inventory(t, id); inventory["in_use"] != true {
		t.Fatalf("inventory after part removal = %v, want it in use", inventory)
	}

	status, answer := record.serve(http.MethodGet, "/api/v1/storage/work/entries?path=data", "")
	if status != http.StatusConflict || errorCode(answer) != "INVENTORY_NOT_USABLE" {
		t.Fatalf("list entries = %d %v, want 409 INVENTORY_NOT_USABLE", status, answer)
	}
	failure := answer["error"].(map[string]any)
	want := map[string]any{"storage_id": record.WorkID(t).String(), "inventory_id": id, "reason": "unreadable"}
	if !reflect.DeepEqual(failure["details"], want) {
		t.Fatalf("details = %v, want %v", failure["details"], want)
	}
	message, ok := failure["message"].(string)
	if !ok || message != "the listing of the inventory in use cannot be read" {
		t.Fatalf("public message = %q, want the fixed inventory refusal", message)
	}
}

// TestANewListingDropsTheOlderManagedListings lists work
// a third time through the production backend: the listing it starts is
// put in use, and the first listing goes, with every file the lister
// wrote for it.
func TestANewListingDropsTheOlderManagedListings(t *testing.T) {
	record := newListerRecord(t)
	first, _ := record.CompletedListing(t)
	second, _ := record.CompletedListing(t)
	storageID := record.Inventory(t, first)["storage_id"].(string)

	status, answer := record.serve(http.MethodPost, "/api/v1/storage/work/inventories", "")
	if status != http.StatusCreated || answer["created"] != true {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	third := answer["inventory"].(map[string]any)["id"].(string)
	ended := record.WaitFor(t, third, "completed", "failed", "interrupted", "canceled")
	if ended["status"] != "completed" || ended["in_use"] != true {
		t.Fatalf("ended = %v", ended)
	}
	if deleted, _ := ended["deleted_inventory_ids"].([]any); !slices.Equal(deleted, []any{first}) {
		t.Errorf("deleted_inventory_ids = %v, want %s", deleted, first)
	}
	record.closeLister(t)

	if got, want := record.ManagedIDs(t), []string{third, second}; !slices.Equal(got, want) {
		t.Fatalf("inventories = %q, want %q", got, want)
	}
	record.WantDropped(t, storageID, first)
	if got := swathtest.FilesOf(record.inventoryFiles(t), first); len(got) != 0 {
		t.Fatalf("files of the dropped inventory = %q", got)
	}
}

// TestASettlementThatFailsToCommitDropsNothing makes the settling
// transaction of a third listing fail at its commit, after retention has
// deleted the first's row and the registration of its folder and has what
// the lister wrote for it: a trigger on that delete leaves a deferred
// foreign-key violation. The transaction rolls back, so every inventory's
// row stays, the second still in use and the third active, the first's
// folder stays registered, and no file is removed, by the process that
// carried the listing nor by a write that settles it (updateStorage with
// inventory_id). Once the failure is lifted, that write settles the third
// and only then is the first dropped, files and all.
func TestASettlementThatFailsToCommitDropsNothing(t *testing.T) {
	record := newListerRecord(t)
	first, _ := record.CompletedListing(t)
	second, _ := record.CompletedListing(t)
	storageID := record.Inventory(t, first)["storage_id"].(string)
	firstFolder := "home/inventories/" + storageID + "/" + first

	db := holdRetention(t, record)
	before := record.inventoryFiles(t)

	status, answer := record.Create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	third := answer["inventory"].(map[string]any)["id"].(string)
	if status, answer := record.waitUntilSettlementFails(t, third); status != http.StatusInternalServerError {
		t.Fatalf("the write of the held settlement = %d %v", status, answer)
	}

	var statuses []string
	rows, err := db.QueryContext(t.Context(), `SELECT i.status || iif(h.inventory_pk = i.inventory_pk, ' in use', '') FROM inventories i LEFT JOIN inventory_selections h ON h.storage_pk = i.storage_pk ORDER BY i.inventory_pk`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var status string
		if err := rows.Scan(&status); err != nil {
			t.Fatal(err)
		}
		statuses = append(statuses, status)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"completed", "completed in use", "running"}; !slices.Equal(statuses, want) {
		t.Fatalf("statuses after the failed settlement = %q, want %q", statuses, want)
	}
	if status, answer := record.serve(http.MethodGet, "/api/v1/storage/work/path?path="+firstFolder, ""); status != http.StatusOK {
		t.Fatalf("the first's folder after the failed settlement = %d %v", status, answer)
	}
	if got := record.inventoryFiles(t); !slices.Equal(swathtest.FilesOf(got, first), swathtest.FilesOf(before, first)) || !slices.Equal(swathtest.FilesOf(got, second), swathtest.FilesOf(before, second)) {
		t.Fatalf("files after the failed settlement = %q, want those of %s and %s as %q", got, first, second, before)
	}

	if _, err := db.ExecContext(t.Context(), `DROP TRIGGER hold_retention`); err != nil {
		t.Fatal(err)
	}
	if status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+third+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage once the hold is lifted = %d %v", status, answer)
	}
	if ended := record.Inventory(t, third); ended["status"] != "completed" || ended["in_use"] != true {
		t.Fatalf("the third once settled = %v", ended)
	}
	if got, want := record.ManagedIDs(t), []string{third, second}; !slices.Equal(got, want) {
		t.Fatalf("inventories = %q, want %q", got, want)
	}
	record.WantDropped(t, storageID, first)
	if got := swathtest.FilesOf(record.inventoryFiles(t), first); len(got) != 0 {
		t.Fatalf("files of the dropped inventory = %q", got)
	}
}

// holdRetention opens the record's database and makes every transaction
// that deletes an inventory fail at its commit, until the trigger
// hold_retention is dropped.
func holdRetention(t *testing.T, record *listerRecord) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+record.home.DatabasePath()+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, statement := range []string{
		`CREATE TABLE hold_commit (inventory_pk INTEGER REFERENCES inventories(inventory_pk) DEFERRABLE INITIALLY DEFERRED)`,
		`CREATE TRIGGER hold_retention AFTER DELETE ON inventories BEGIN INSERT INTO hold_commit VALUES (OLD.inventory_pk); END`,
	} {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	holdsAtCommit(t, db)
	return db
}

// TestAReadThatSettlesAListingDropsNothing leaves a third listing of work
// completed with no process carrying it: its settlement by the process,
// and by updateStorage, fails at its commit until the hold is lifted.
// A read then settles it completed. getInventory, which names it, puts it
// in use; listInventories puts nothing in use and records why. Neither
// applies retention: every earlier inventory stays, with its files.
func TestAReadThatSettlesAListingDropsNothing(t *testing.T) {
	for _, read := range []string{"getInventory", "listInventories"} {
		t.Run(read, func(t *testing.T) {
			record := newListerRecord(t)
			first, _ := record.CompletedListing(t)
			second, _ := record.CompletedListing(t)
			db := holdRetention(t, record)
			status, answer := record.Create(t, "")
			if status != http.StatusCreated {
				t.Fatalf("createInventory = %d %v", status, answer)
			}
			third := answer["inventory"].(map[string]any)["id"].(string)
			if status, answer := record.waitUntilSettlementFails(t, third); status != http.StatusInternalServerError {
				t.Fatalf("the write of the held settlement = %d %v", status, answer)
			}
			if _, err := db.ExecContext(t.Context(), `DROP TRIGGER hold_retention`); err != nil {
				t.Fatal(err)
			}
			before := record.inventoryFiles(t)

			var settled map[string]any
			if read == "getInventory" {
				settled = record.Inventory(t, third)
			} else {
				items := record.inventoriesOf(t, "storage=work")["items"].([]any)
				settled = items[0].(map[string]any)
			}
			useError, _ := settled["use_error"].(map[string]any)
			details, _ := useError["details"].(map[string]any)
			switch {
			case settled["id"] != third || settled["status"] != "completed":
				t.Fatalf("settled = %v", settled)
			case read == "getInventory" && (settled["in_use"] != true || useError != nil):
				t.Fatalf("getInventory did not put it in use: %v", settled)
			case read == "listInventories" && (settled["in_use"] != false || useError["code"] != "INVENTORY_NOT_USABLE" || details["reason"] != "settled_by_list"):
				t.Fatalf("listInventories put it in use or did not say why not: %v", settled)
			}
			if got, want := record.ManagedIDs(t), []string{third, second, first}; !slices.Equal(got, want) {
				t.Fatalf("inventories = %q, want %q", got, want)
			}
			if got := record.inventoryFiles(t); !slices.Equal(swathtest.FilesOf(got, first), swathtest.FilesOf(before, first)) || len(swathtest.FilesOf(got, first)) == 0 {
				t.Fatalf("files of the first = %q, want %q", swathtest.FilesOf(got, first), swathtest.FilesOf(before, first))
			}
		})
	}
}

// holdsAtCommit checks that, with foreign keys on as the production open
// sets them, a row of hold_commit that refers to no inventory fails a
// transaction at its commit, not at its insert.
func holdsAtCommit(t *testing.T, db *sql.DB) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(t.Context(), `INSERT INTO hold_commit VALUES (0)`); err != nil {
		t.Fatalf("the hold failed at its insert: %v", err)
	}
	if err := tx.Commit(); err == nil {
		t.Fatal("the hold committed")
	}
}

// TestAServerLogsARetentionFailure lists work three times through a
// server's record, with the folder of the first inventory made read-only
// after it is written: settling the third drops the first, whose files
// cannot then be removed, and the default logger, where varve serve's
// lines go, has the one line saying so, naming the third.
func TestAServerLogsARetentionFailure(t *testing.T) {
	if testtemp.IsRoot() {
		t.Skip("root can remove files from a read-only folder")
	}
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("atlas\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	home := Home(filepath.Join(work, "home"))
	selected, err := OpenServerWith(t.Context(), home, "test", nil, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = selected.Close() })
	record := wrapListerRecord(&swathtest.ListerRecord{Backend: selected.backend, Store: selected.store, ServeFunc: wiredServer(t, selected.backend), Home: string(home), Work: work})
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "work", "filesystem": {"path": `+swathtest.JSONFilesystemPath(work)+`}}`); status != http.StatusCreated {
		t.Fatalf("add work: %d %v", status, added)
	}

	_, firstFolder := record.CompletedListing(t)
	holdRetentionFiles(t, firstFolder)
	record.CompletedListing(t)
	third, _ := record.CompletedListing(t)
	record.closeLister(t)

	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "level=ERROR") ||
		!strings.Contains(lines[0], `msg="listing files not all removed after retention"`) || !strings.Contains(lines[0], "inventory_id="+third) {
		t.Fatalf("log %q", log.String())
	}
}
