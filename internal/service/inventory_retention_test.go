// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
)

// closeLister stops the record's lister and waits until every listing it
// carried has settled and what that settlement left to do after its
// commit is done.
func (record *listerRecord) closeLister(t *testing.T) {
	t.Helper()
	if err := record.backend.Lister.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// wantDropped checks that the inventory id has no row and no registered
// folder left.
func (record *listerRecord) wantDropped(t *testing.T, storageID, id string) {
	t.Helper()
	if status, answer := record.serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusNotFound {
		t.Fatalf("getInventory of the dropped %s = %d %v", id, status, answer)
	}
	registered := "home/inventories/" + storageID + "/" + id
	if status, answer := record.serve(http.MethodGet, "/api/v1/storage/work/path?path="+registered, ""); status != http.StatusNotFound {
		t.Fatalf("the dropped inventory's folder is still registered: %d %v", status, answer)
	}
}

// managedIDs is the IDs of the storage's inventories, newest first.
func (record *listerRecord) managedIDs(t *testing.T) []string {
	t.Helper()
	status, answer := record.serve(http.MethodGet, "/api/v1/inventories?storage=work", "")
	if status != http.StatusOK {
		t.Fatalf("listInventories = %d %v", status, answer)
	}
	var ids []string
	for _, item := range answer["items"].([]any) {
		ids = append(ids, item.(map[string]any)["id"].(string))
	}
	return ids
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
	first, firstFolder := record.completedListing(t)
	second, _ := record.completedListing(t)
	storageID := record.inventory(t, first)["storage_id"].(string)

	writeNote(t, firstFolder)
	outside := filepath.Join(t.TempDir(), "data")
	if err := os.Rename(filepath.Join(firstFolder, "data"), outside); err != nil {
		t.Fatal(err)
	}
	// A symlink replacing the entire data directory stops cleanup.
	testtemp.DirectoryLink(t, outside, filepath.Join(firstFolder, "data"))
	behindLink := filesUnder(t, outside)
	if len(behindLink) == 0 {
		t.Fatal("the listing wrote nothing in its data folder")
	}
	before := record.inventoryFiles(t)
	firstFiles := filesOf(before, first)
	secondFiles := filesOf(before, second)

	third, _ := record.completedListing(t)
	record.closeLister(t)

	if got, want := record.managedIDs(t), []string{third, second}; !slices.Equal(got, want) {
		t.Fatalf("inventories = %q, want %q", got, want)
	}
	record.wantDropped(t, storageID, first)
	left := record.inventoryFiles(t)
	if got := filesOf(left, first); !slices.Equal(got, firstFiles) {
		t.Fatalf("files of the dropped inventory = %q, want %q", got, firstFiles)
	}
	if got := filesUnder(t, outside); !slices.Equal(got, behindLink) {
		t.Fatalf("behind the link = %q, want %q", got, behindLink)
	}
	if got := filesOf(left, second); !slices.Equal(got, secondFiles) {
		t.Fatalf("files of the kept inventory = %q, want %q", got, secondFiles)
	}
	if len(filesOf(left, third)) == 0 {
		t.Fatalf("the inventory in use has no files: %q", left)
	}
}

// TestLatestRetentionWhilePaging holds the reader before it opens the
// inventory view. Its lease must survive replacement and cache eviction
// long enough to finish the page with a cursor for the retired listing.
func TestLatestRetentionWhilePaging(t *testing.T) {
	record := newListerRecord(t)
	first, _ := record.completedListing(t)
	storageID := record.inventory(t, first)["storage_id"].(string)
	id, err := extid.ParseStorageID(storageID)
	if err != nil {
		t.Fatal(err)
	}

	record.useLatestRetention(t)

	// Give the paging reader its own browser over the already configured store.
	store := record.store
	source := newListingReads(store, "")
	defer source.Close()
	service := teststorage.NewExplore(store, explore.Readers{Buckets: source}, nil)

	held := make(chan struct{})
	proceed := make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		close(held)
		<-proceed
		return swathsource.OpenInventory(dataset)
	}

	request := explore.EntriesRequest{Limit: 1}
	type pageResult struct {
		cursor *string
		err    error
	}
	result := make(chan pageResult, 1)
	go func() {
		page, err := service.ListEntries(t.Context(), id, "data", request)
		result <- pageResult{cursor: page.NextCursor, err: err}
	}()
	select {
	case <-held:
	case page := <-result:
		t.Fatalf("reader exited before holding its lease: %v", page.err)
	case <-time.After(10 * time.Second):
		t.Fatal("reader did not reach the page barrier")
	}

	second, _ := record.completedListing(t)
	record.closeLister(t)
	if got := record.managedIDs(t); !slices.Equal(got, []string{second}) {
		t.Errorf("inventories after replacement = %v, want only %s", got, second)
	}
	record.wantDropped(t, storageID, first)
	if files := filesOf(record.inventoryFiles(t), first); len(files) != 0 {
		t.Errorf("retired listing still has files: %v", files)
	}

	source.inventories.forget(id)
	release()
	select {
	case page := <-result:
		if page.err != nil || page.cursor == nil {
			t.Fatalf("in-flight page cursor = %v, error = %v", page.cursor, page.err)
		}
		request.Cursor = page.cursor
	case <-time.After(10 * time.Second):
		t.Fatal("reader did not finish after releasing the page barrier")
	}

	source.openInventory = swathsource.OpenInventory
	if _, err := service.ListEntries(t.Context(), id, "data", request); !hasCode(err, apierr.CodeInvalidCursor) {
		t.Fatalf("cursor for retired listing = %v, want INVALID_CURSOR", err)
	}
}

func (record *listerRecord) useLatestRetention(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+record.home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "UPDATE storage_resources SET inventory_retention = 'latest' WHERE slug = 'work'"); err != nil {
		t.Fatal(err)
	}
}

// TestLatestRetentionDuringAdmission pauses a cold admission between its
// manifest read and its first data-part open, as in reopenSwathListing.
func TestLatestRetentionDuringAdmission(t *testing.T) {
	record := newListerRecord(t)
	first, folder := record.completedListing(t)
	storageID := record.inventory(t, first)["storage_id"].(string)
	id, err := extid.ParseStorageID(storageID)
	if err != nil {
		t.Fatal(err)
	}
	record.useLatestRetention(t)

	browser := newInventoryBrowser(record.store)
	defer browser.Close()
	handle, found, err := browser.handle(t.Context(), id)
	if err != nil || !found || handle.Location != folder {
		t.Fatalf("first listing handle = %v, found = %v, error = %v", handle, found, err)
	}

	lease, err := browser.acquireWith(t.Context(), inventorySource{}, id, handle, func(ctx context.Context, handle storage.InventoryHandleRecord, _ inventorySource, _ *objfile.ByteCache) (*swathListing, error) {
		listing, err := openLocalDataset(ctx, handle.Location, seekparquet.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if len(listing.dataset.Metadata().Manifest.Parts) == 0 {
			_ = listing.Close()
			t.Fatal("manifest has no data part left to open")
		}

		// Hold admission here until replacement has retired the row and files.
		record.completedListing(t)
		record.closeLister(t)
		record.wantDropped(t, storageID, first)
		if err := listing.dataset.CheckSchema(ctx); err != nil {
			return nil, errors.Join(err, listing.Close())
		}
		return listing, nil
	})
	defer lease.release()
	if !hasCode(err, apierr.CodeInvalidCursor) {
		t.Fatalf("open inventory parts after replacement: %v, want INVALID_CURSOR", err)
	}
}

// TestColdAdmissionMissingPartHidesStorageError checks the public refusal
// when the inventory is still in use but one part is missing.
func TestColdAdmissionMissingPartHidesStorageError(t *testing.T) {
	record := newListerRecord(t)
	id, folder := record.completedListing(t)
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}

	const part = "part-00000.parquet"
	if err := os.Remove(filepath.Join(folder, "data", part)); err != nil {
		t.Fatal(err)
	}
	record = openListerRecord(t, record.home, record.work)
	if inventory := record.inventory(t, id); inventory["in_use"] != true {
		t.Fatalf("inventory after part removal = %v, want it in use", inventory)
	}

	status, answer := record.serve(http.MethodGet, "/api/v1/storage/work/entries?path=data", "")
	if status != http.StatusBadRequest || errorCode(answer) != "INVALID_REQUEST" {
		t.Fatalf("list entries = %d %v, want 400 INVALID_REQUEST", status, answer)
	}
	failure := answer["error"].(map[string]any)
	message, ok := failure["message"].(string)
	if !ok || message != "attached Swath inventory is refused; re-attach a Swath dataset" {
		t.Fatalf("public message = %q, want the fixed inventory refusal", message)
	}
}

// TestARootRefreshDropsTheOlderManagedListings refreshes the root of work
// a third time through the production backend: the listing it starts is
// put in use, and the first listing goes, with every file the lister
// wrote for it.
func TestARootRefreshDropsTheOlderManagedListings(t *testing.T) {
	record := newListerRecord(t)
	first, _ := record.completedListing(t)
	second, _ := record.completedListing(t)
	storageID := record.inventory(t, first)["storage_id"].(string)

	status, answer := record.serve(http.MethodPost, "/api/v1/storage/work/path/refresh?path=", "")
	if status != http.StatusAccepted || answer["created"] != true {
		t.Fatalf("refreshPath of the root = %d %v", status, answer)
	}
	third := answer["inventory"].(map[string]any)["id"].(string)
	if ended := record.waitFor(t, third, "completed", "failed", "interrupted", "canceled"); ended["status"] != "completed" || ended["in_use"] != true {
		t.Fatalf("ended = %v", ended)
	}
	record.closeLister(t)

	if got, want := record.managedIDs(t), []string{third, second}; !slices.Equal(got, want) {
		t.Fatalf("inventories = %q, want %q", got, want)
	}
	record.wantDropped(t, storageID, first)
	if got := filesOf(record.inventoryFiles(t), first); len(got) != 0 {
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
	first, _ := record.completedListing(t)
	second, _ := record.completedListing(t)
	storageID := record.inventory(t, first)["storage_id"].(string)
	firstFolder := "home/inventories/" + storageID + "/" + first

	db := holdRetention(t, record)
	before := record.inventoryFiles(t)

	status, answer := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	third := answer["inventory"].(map[string]any)["id"].(string)
	if status, answer := record.waitUntilSettlementFails(t, third); status != http.StatusInternalServerError {
		t.Fatalf("the write of the held settlement = %d %v", status, answer)
	}

	var statuses []string
	rows, err := db.QueryContext(t.Context(), `SELECT i.status || iif(s.inventory_id = i.id, ' in use', '') FROM inventories i JOIN storage_resources s USING (storage_pk) ORDER BY i.inventory_pk`)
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
	if got := record.inventoryFiles(t); !slices.Equal(filesOf(got, first), filesOf(before, first)) || !slices.Equal(filesOf(got, second), filesOf(before, second)) {
		t.Fatalf("files after the failed settlement = %q, want those of %s and %s as %q", got, first, second, before)
	}

	if _, err := db.ExecContext(t.Context(), `DROP TRIGGER hold_retention`); err != nil {
		t.Fatal(err)
	}
	if status, answer := record.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+third+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage once the hold is lifted = %d %v", status, answer)
	}
	if ended := record.inventory(t, third); ended["status"] != "completed" || ended["in_use"] != true {
		t.Fatalf("the third once settled = %v", ended)
	}
	if got, want := record.managedIDs(t), []string{third, second}; !slices.Equal(got, want) {
		t.Fatalf("inventories = %q, want %q", got, want)
	}
	record.wantDropped(t, storageID, first)
	if got := filesOf(record.inventoryFiles(t), first); len(got) != 0 {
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
			first, _ := record.completedListing(t)
			second, _ := record.completedListing(t)
			db := holdRetention(t, record)
			status, answer := record.create(t, "")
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
				settled = record.inventory(t, third)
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
			if got, want := record.managedIDs(t), []string{third, second, first}; !slices.Equal(got, want) {
				t.Fatalf("inventories = %q, want %q", got, want)
			}
			if got := record.inventoryFiles(t); !slices.Equal(filesOf(got, first), filesOf(before, first)) || len(filesOf(got, first)) == 0 {
				t.Fatalf("files of the first = %q, want %q", filesOf(got, first), filesOf(before, first))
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
