// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"golang.org/x/sys/unix"
)

type localObservationResolver struct{}

func (localObservationResolver) Resolve(_ context.Context, _ extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	locator, _ := binding.FilesystemLocator()
	return localfs.NewSource("test").Bind(locator)
}

// TestLivePathFactsAndMetadataClock refreshes a folder live and records
// what it found, and the clock's times as the record's: a clock given to
// the nanosecond is kept to the microsecond, and so is the file's modified
// time where the filesystem keeps nanoseconds.
func TestLivePathFactsAndMetadataClock(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "folder")
	empty := filepath.Join(folder, "empty")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "file")
	if err := os.WriteFile(file, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, filepath.Join(folder, "second-link")); err != nil {
		t.Fatal(err)
	}
	modified := time.Date(2026, 11, 25, 16, 48, 41, 192735911, time.UTC)
	if err := os.Chtimes(file, modified, modified); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	keptNanoseconds := info.ModTime().Equal(modified)

	// The clock gives nanoseconds; the record keeps the microsecond.
	now := time.Date(2026, 11, 26, 12, 0, 0, 123456789, time.UTC)
	registered := time.Date(2026, 11, 26, 12, 0, 0, 123456000, time.UTC)
	clock := func() time.Time { return now }
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, clock, nil)
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	locator := (&url.URL{Scheme: "file", Path: root}).String()
	if _, _, err := store.CreateFilesystem(ctx, storage.FilesystemRecord{
		ID: id.Payload, DeclaredLocator: locator, CurrentLocator: locator,
		LiveListing: true, CreatedAt: now, UpdatedAt: now,
	}, testOwnMachine); err != nil {
		t.Fatal(err)
	}
	writes := map[string]storage.PathWrite{}
	for _, path := range []string{"folder", "folder/empty", "folder/file"} {
		write, err := service.CreatePath(ctx, id, path, storage.PathPatch{Description: new("sample")})
		if err != nil {
			t.Fatal(err)
		}
		writes[path] = write
	}
	written := writes["folder"].State
	if written.Registration == nil || written.RegistrationKey == 0 || !written.Registration.RegisteredAt.Equal(registered) {
		t.Fatalf("folder registration = %+v, key %d, want one registered at %v", written.Registration, written.RegistrationKey, registered)
	}

	now = registered.Add(time.Hour)
	refresher := storage.NewRefresher(store, localObservationResolver{}, service, clock)
	if _, err := refresher.ObserveFirst(ctx, id, "folder", written.RegistrationKey, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if _, err := refresher.RefreshPath(ctx, id, "folder", storage.PathRefreshRequest{}); err != nil {
		t.Fatal(err)
	}
	read := func(path string) storage.PathRecord {
		t.Helper()
		record, err := store.GetRegisteredPath(ctx, id.Owner(), path)
		if err != nil || record.Observation == nil {
			t.Fatalf("read %s = %+v, %v", path, record, err)
		}
		if record.Observation.Source != storage.ObservationSourceLive || record.Observation.InventoryID != nil {
			t.Fatalf("%s provenance = %+v", path, record.Observation)
		}
		return record
	}
	entry := read("folder/file").Observation.Exact
	fileBlocks := pathAllocation(t, file)
	if entry == nil || entry.SizeBytes == nil || *entry.SizeBytes != 3 || entry.AllocatedBytes == nil || *entry.AllocatedBytes != fileBlocks {
		t.Fatalf("file entry = %+v, want size 3 and allocation %d", entry, fileBlocks)
	}
	if cut := time.Date(2026, 11, 25, 16, 48, 41, 192735000, time.UTC); entry.ModifiedAt == nil || keptNanoseconds && !entry.ModifiedAt.Equal(cut) {
		t.Fatalf("file modified at %v, want the file's time cut to the microsecond, %v", entry.ModifiedAt, cut)
	}

	folderRecord := read("folder")
	stats := folderRecord.Observation.Stats
	folderBlocks := pathAllocation(t, folder) + pathAllocation(t, empty) + fileBlocks
	if stats == nil || stats.Count != 1 || stats.SizeBytes == nil || *stats.SizeBytes != 3 || stats.AllocatedBytes == nil || *stats.AllocatedBytes != folderBlocks {
		t.Fatalf("folder subtree = %+v, want one file, size 3 and allocation %d", stats, folderBlocks)
	}
	emptyStats := read("folder/empty").Observation.Stats
	emptyBlocks := pathAllocation(t, empty)
	if emptyStats == nil || emptyStats.SizeBytes == nil || *emptyStats.SizeBytes != 0 || emptyStats.AllocatedBytes == nil || *emptyStats.AllocatedBytes != emptyBlocks {
		t.Fatalf("empty subtree = %+v, want size 0 and allocation %d", emptyStats, emptyBlocks)
	}

	if !folderRecord.UpdatedAt.Equal(registered) {
		t.Fatalf("updated_at after refresh = %v, want %v", folderRecord.UpdatedAt, registered)
	}
	now = time.Date(2026, 11, 26, 15, 0, 0, 987654321, time.UTC)
	if _, err := service.UpdatePath(ctx, id, "folder", storage.PathPatch{Tags: map[string]*string{"project": new("one")}}); err != nil {
		t.Fatal(err)
	}
	if got, want := read("folder").UpdatedAt, time.Date(2026, 11, 26, 15, 0, 0, 987654000, time.UTC); !got.Equal(want) {
		t.Fatalf("updated_at after tag write = %v, want %v", got, want)
	}
}

func pathAllocation(t *testing.T, path string) int64 {
	t.Helper()
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		t.Fatal(err)
	}
	return stat.Blocks * 512
}
