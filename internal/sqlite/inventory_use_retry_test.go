// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	sqliteDriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// writerHeld reports whether a write transaction holds the record at
// path: another connection, which does not wait, cannot begin one.
func writerHeld(t *testing.T, path string) bool {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=rw&_pragma=busy_timeout(0)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	tx, err := db.BeginTx(t.Context(), nil)
	var sqliteError *sqliteDriver.Error
	if errors.As(err, &sqliteError) && sqliteError.Code()&0xff == sqlite3.SQLITE_BUSY {
		return true
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback()
	return false
}

// recordPath is the file of store's record.
func recordPath(t *testing.T, store *Store) string {
	t.Helper()
	var seq int
	var name, file string
	if err := store.db.QueryRowContext(t.Context(), "PRAGMA database_list").Scan(&seq, &name, &file); err != nil {
		t.Fatal(err)
	}
	return file
}

// Settling a listing of the Filesystem that holds the home registers
// Varve's own folder in its transaction, after the listing's read was
// prepared: the listing is read for it with the record's writer free, and
// the settlement's next try puts the listing in use with it observed.
func TestSettlingTheHoldersListingReadsItsFolderOutsideTheTransaction(t *testing.T) {
	fixture := newSettleFixture(t)
	path := recordPath(t, fixture.store)
	id := insertTestInventory(t, fixture.store, fixture.holder, 1)
	ended := useBegan.Add(time.Hour)

	use := testInventoryUse(fixture.holder, id, storage.InventoryHandleRecord{PublishedAt: ended, ManifestSHA256: strings.Repeat("a", 64)})
	rows, err := fixture.store.RegisteredPathsUnder(t.Context(), fixture.holder, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		use.Read.Captured[row.Path] = true
	}
	var asked []string
	use.ReadMore = func(_ context.Context, paths []string) (storage.PathRead, error) {
		asked = append(asked, paths...)
		if writerHeld(t, path) {
			t.Error("the listing was read with the record's writer held")
		}
		folder := foundObject()
		folder.Kind = observation.KindDirectory
		return storage.PathRead{Found: map[string]storage.ObservationRecord{"home/inventories": folder}}, nil
	}
	plan := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow {
		return []storage.OwnFolderRow{{Path: "home/inventories"}}
	}

	count := int64(1)
	settlement := storage.ListingSettlement{
		ID:         id,
		StorageID:  fixture.holder,
		Attempt:    1,
		Status:     storage.InventoryCompleted,
		FinishedAt: ended,
		Result:     &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: &count, ListingStartedAt: &useBegan, ListingFinishedAt: ended, ManifestSHA256: strings.Repeat("a", 64)},
		Use:        &use,
	}
	settled, folders, err := fixture.store.SettleListing(t.Context(), settlement, fixture.home.Directory, plan)
	if err != nil || !settled {
		t.Fatalf("settle = (%t, %v)", settled, err)
	}

	if !slices.Equal(asked, []string{"home/inventories"}) {
		t.Fatalf("read again = %v, want [home/inventories]", asked)
	}
	committed, err := fixture.store.GetMetadataState(t.Context(), fixture.holder.Owner(), "home/inventories")
	if err != nil {
		t.Fatal(err)
	}
	if len(folders.Registered) != 1 || folders.Registered[0].Path != "home/inventories" || committed.RegistrationKey == 0 || folders.Registered[0].Key != committed.RegistrationKey {
		t.Fatalf("registered = %v, want home/inventories with the key %d it committed", folders.Registered, committed.RegistrationKey)
	}
	after, err := fixture.store.RegisteredPathsUnder(t.Context(), fixture.holder, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range after {
		if row.ObservedAt == nil {
			t.Errorf("%q has no observation", row.Path)
		}
	}
}

// Paths registered while each retry reads the listing are read in the
// next, at most useRetries times; the last try then reads them inside its
// transaction, holding the record's writer, and a reader of the record
// sees none of what that transaction writes while it is open.
func TestUseInventoryReadsInsideItsTransactionWhenRetriesRunOut(t *testing.T) {
	record := newUseRecord(t)
	ended := useBegan.Add(time.Hour)
	first := record.completed(t, 1, ended)
	use := record.use(t, first, ended)
	registerTestPath(t, record.store, record.bucket, "late-0", storage.RegisterPathInput{}, ended)
	reader, err := Open(t.Context(), record.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	var asked []string
	var held []bool
	use.ReadMore = func(ctx context.Context, paths []string) (storage.PathRead, error) {
		asked = append(asked, paths...)
		held = append(held, writerHeld(t, record.path))
		if !held[len(held)-1] && len(held) <= useRetries {
			// Another registration arrives while the listing is read.
			if _, err := record.store.ApplyRegistrationsAtomically(ctx, record.bucket, []storage.RegistrationWrite{{Path: fmt.Sprintf("late-%d", len(held))}}, ended); err != nil {
				return storage.PathRead{}, err
			}
		}
		if held[len(held)-1] {
			rows, err := reader.RegisteredPathsUnder(ctx, record.bucket, "")
			if err != nil {
				return storage.PathRead{}, err
			}
			for _, row := range rows {
				if row.ObservedAt != nil {
					t.Errorf("a reader saw %q observed before the use committed", row.Path)
				}
			}
		}
		found := map[string]storage.ObservationRecord{}
		for _, path := range paths {
			found[path] = foundObject()
		}
		return storage.PathRead{Found: found}, nil
	}
	result, err := record.store.PutInventoryInUse(t.Context(), use, inventoryTestTime)
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"late-0", "late-1", "late-2", "late-3"}; !slices.Equal(asked, want) {
		t.Fatalf("read again = %v, want %v", asked, want)
	}
	if want := []bool{false, false, false, true}; !slices.Equal(held, want) {
		t.Fatalf("writer held at each read = %v, want %v", held, want)
	}
	if result.Refresh.UpdatedCount != 6 || !result.Changed {
		t.Fatalf("result = %+v", result)
	}
	for path, at := range record.observedAt(t) {
		if !at.Equal(ended) {
			t.Errorf("%q observed at %v, want %v", path, at, ended)
		}
	}
}
