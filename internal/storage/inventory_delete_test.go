// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/fileuri"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// deletionFixture is a record whose Filesystem holds Varve's home, with
// one managed inventory of it pending, as a listing whose process died
// leaves it, and the files that listing wrote with a person's note among
// them.
type deletionFixture struct {
	store       *storesqlite.Store
	home        string
	inventories string
	filesystem  extid.StorageID
	pending     storage.InventoryRecord
	files       swathlist.InventoryFiles
}

func newDeletionFixture(t *testing.T) deletionFixture {
	t.Helper()
	ctx := t.Context()
	directory := t.TempDir()
	store := openTestStore(ctx, t, filepath.Join(directory, "varve.db"))

	now := time.Now().UTC()
	record := storage.FilesystemRecord{ID: extid.Payload{1}, Slug: new("work"), DeclaredLocator: fileuri.FromPath(directory), CurrentLocator: fileuri.FromPath(directory), CreatedAt: now, UpdatedAt: now}
	addRecordedVolume(t, ctx, store, record)
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: record.ID}}

	pending, created, err := store.InsertPendingInventory(ctx, storage.PendingInventory{ID: extid.Payload{0xa0, 1}, StorageID: filesystem, RequestedAt: now})
	if err != nil || !created {
		t.Fatalf("insert pending inventory = (%t, %v)", created, err)
	}

	home := filepath.Join(directory, "home")
	inventories := filepath.Join(home, "inventories")
	files := swathlist.NewInventoryFiles(inventories, filesystem.String(), extid.NewInventoryID(pending.ID).String())
	for path, content := range map[string]string{
		filepath.Join(files.Folder(), "data", "part-00000.parquet"): "part",
		filepath.Join(files.Folder(), ".swath", "lock"):             "",
		filepath.Join(files.Folder(), "a-note-of-mine.txt"):         "mine",
		files.OwnerPath():      "",
		files.SupervisorPath(): "",
		files.ReportPath(1):    "{}",
		files.LogPath(1):       "log",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return deletionFixture{store: store, home: home, inventories: inventories, filesystem: filesystem, pending: pending, files: files}
}

// RemoveListings is the fixture's home's, as a storage.ListingFilesRemover.
func (fixture deletionFixture) RemoveListings(ctx context.Context, listings []storage.ListingFiles) error {
	var errs []error
	for _, listing := range listings {
		files := swathlist.NewInventoryFiles(fixture.inventories, listing.StorageID.String(), extid.NewInventoryID(listing.InventoryID).String())
		errs = append(errs, swathlist.RemoveInventoryFiles(ctx, files, listing.Attempts))
	}
	return errors.Join(errs...)
}

// RemoveStorageFolder is the fixture's home's, as a
// storage.ListingFilesRemover.
func (fixture deletionFixture) RemoveStorageFolder(_ context.Context, storageID extid.StorageID) error {
	return swathlist.RemoveStorageFolder(fixture.inventories, storageID.String())
}

// crashingRemover hands the listings it is given to handed and fails with
// crash, as a crash after the commit leaves the files.
type crashingRemover struct {
	handed *[]storage.ListingFiles
	crash  error
}

func (remover crashingRemover) RemoveListings(_ context.Context, listings []storage.ListingFiles) error {
	*remover.handed = listings
	return remover.crash
}

func (remover crashingRemover) RemoveStorageFolder(context.Context, extid.StorageID) error {
	return remover.crash
}

// left is every file under the home's inventories folder.
func (fixture deletionFixture) left(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(fixture.inventories, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			relative, _ := filepath.Rel(fixture.inventories, path)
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

// diedListing settles, as the lister's ReadSettled does, a listing whose
// carrying process has died when it is among what is read: it is
// interrupted.
type diedListing struct {
	store   *storesqlite.Store
	listing storage.InventoryRecord
}

func (died diedListing) ReadSettled(ctx context.Context, read func() ([]storage.InventoryRecord, error)) ([]storage.InventoryRecord, error) {
	records, err := read()
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		if record.ID == died.listing.ID && record.Status.Active() {
			if err := died.settle(ctx); err != nil {
				return nil, err
			}
			return read()
		}
	}
	return records, nil
}

func (died diedListing) settle(ctx context.Context) error {
	settlement := storage.ListingSettlement{
		ID:         died.listing.ID,
		StorageID:  died.listing.StorageID,
		Attempt:    *died.listing.Attempt,
		Status:     storage.InventoryInterrupted,
		FinishedAt: time.Now().UTC(),
	}
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	settled, _, err := died.store.SettleListing(ctx, settlement, "", noFolders)
	if err == nil && !settled {
		err = errors.New("the listing was no longer active")
	}
	return err
}

// TestDeleteInventorySettlesAStoppedListingFirst deletes a listing whose
// carrying process died: unsettled it is refused as active and keeps every
// file; settled first, it reads as interrupted and is deleted, and only the
// lister's files go.
func TestDeleteInventorySettlesAStoppedListingFirst(t *testing.T) {
	fixture := newDeletionFixture(t)
	before := fixture.left(t)

	unsettled := storage.NewInventoryDeleter(fixture.store, nil, fixture, fixture.home)
	_, err := unsettled.Delete(t.Context(), fixture.pending.ID)
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != "INVENTORY_ACTIVE" {
		t.Fatalf("delete of an unsettled listing = %v, want INVENTORY_ACTIVE", err)
	}
	if got := fixture.left(t); !slices.Equal(got, before) {
		t.Fatalf("files after a refusal = %q, want %q", got, before)
	}

	deleter := storage.NewInventoryDeleter(fixture.store, diedListing{fixture.store, fixture.pending}, fixture, fixture.home)
	deletion, err := deleter.Delete(t.Context(), fixture.pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	if deletion.Inventory.Status != storage.InventoryInterrupted {
		t.Fatalf("deletion = %+v", deletion)
	}
	if err := deletion.RemoveFiles(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.GetInventoryRecord(t.Context(), fixture.pending.ID); !errors.Is(err, storage.ErrInventoryNotFound) {
		t.Fatalf("deleted inventory read = %v", err)
	}
	note := fixture.filesystem.String() + "/" + extid.NewInventoryID(fixture.pending.ID).String() + "/a-note-of-mine.txt"
	if got := fixture.left(t); !slices.Equal(got, []string{note}) {
		t.Fatalf("files after the delete = %q, want the note alone", got)
	}
}

// TestDeleteInventoryCleanupAfterACrash deletes an inventory whose cleanup
// never runs, as a crash after the commit leaves it: the row is gone, only
// files remain, and a later cleanup of the same list removes the lister's
// and leaves the note.
func TestDeleteInventoryCleanupAfterACrash(t *testing.T) {
	fixture := newDeletionFixture(t)
	if err := (diedListing{fixture.store, fixture.pending}).settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := fixture.left(t)

	var handed []storage.ListingFiles
	crash := errors.New("crashed before the cleanup")
	crashed := crashingRemover{handed: &handed, crash: crash}
	deletion, err := storage.NewInventoryDeleter(fixture.store, nil, crashed, fixture.home).Delete(t.Context(), fixture.pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := deletion.RemoveFiles(t.Context()); !errors.Is(err, crash) {
		t.Fatalf("cleanup = %v, want the crash", err)
	}
	if _, err := fixture.store.GetInventoryRecord(t.Context(), fixture.pending.ID); !errors.Is(err, storage.ErrInventoryNotFound) {
		t.Fatalf("deleted inventory read = %v", err)
	}
	if got := fixture.left(t); !slices.Equal(got, before) {
		t.Fatalf("files after the crash = %q, want %q", got, before)
	}

	if err := fixture.RemoveListings(t.Context(), handed); err != nil {
		t.Fatal(err)
	}
	note := fixture.filesystem.String() + "/" + extid.NewInventoryID(fixture.pending.ID).String() + "/a-note-of-mine.txt"
	if got := fixture.left(t); !slices.Equal(got, []string{note}) {
		t.Fatalf("files after the later cleanup = %q, want the note alone", got)
	}
}

// TestInventoryDeletionRefusal refuses deleting an inventory that is
// being listed with INVENTORY_ACTIVE, then the one in use with
// INVENTORY_IN_USE, and lets any other be deleted.
func TestInventoryDeletionRefusal(t *testing.T) {
	work := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	for _, test := range []struct {
		name   string
		status storage.InventoryStatus
		inUse  bool
		code   apierr.Code
	}{
		{"completed", storage.InventoryCompleted, false, ""},
		{"failed", storage.InventoryFailed, false, ""},
		{"in use", storage.InventoryCompleted, true, apierr.CodeInventoryInUse},
		{"running", storage.InventoryRunning, false, apierr.CodeInventoryActive},
		{"running and in use", storage.InventoryRunning, true, apierr.CodeInventoryActive},
	} {
		err := storage.InventoryDeletionRefusal(storage.InventoryRecord{ID: extid.Payload{2}, StorageID: work, Status: test.status, InUse: test.inUse})
		var refusal *apierr.Error
		switch {
		case test.code == "" && err != nil:
			t.Errorf("%s: %v, want it deleted", test.name, err)
		case test.code != "" && (!errors.As(err, &refusal) || refusal.Code() != test.code):
			t.Errorf("%s: %v, want %s", test.name, err, test.code)
		}
	}
}
