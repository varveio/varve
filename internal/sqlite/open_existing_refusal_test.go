// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestOpenExistingRefusalLeavesTheRecordFilesUnchanged refuses records whose
// committed frames are still in the -wal file, as a process that died holding
// them leaves them, or whose -wal file a checkpoint emptied, and checks that
// the refusal leaves the database, -wal and -shm files as they were, in
// content and existence.
func TestOpenExistingRefusalLeavesTheRecordFilesUnchanged(t *testing.T) {
	refused := []struct {
		name  string
		leave func(t *testing.T, path string)
	}{
		{name: "version 999 in WAL", leave: leaveNewerWAL},
		{name: "version 0 in WAL", leave: leaveWriteAheadLog},
		{name: "version 999 checkpointed", leave: leaveCheckpointedNewerWAL},
		{name: "version 999 checkpointed without -shm", leave: func(t *testing.T, path string) {
			leaveCheckpointedNewerWAL(t, path)
			if err := os.Remove(path + "-shm"); err != nil {
				t.Fatal(err)
			}
		}},
	}

	for _, state := range refused {
		t.Run(state.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "varve.db")
			state.leave(t, path)
			files := []string{path, path + "-wal", path + "-shm"}
			before := snapshotFiles(t, files)

			store, err := OpenExisting(context.Background(), path)
			if err == nil {
				_ = store.Close()
				t.Fatal("OpenExisting opened a record at another schema version")
			}

			requireFilesUnchanged(t, "refusal", before)
		})
	}
}

// TestOpenExistingFailureAfterWritableOpenLeavesTheRecordUnchanged cancels
// the open while it prepares the Store's statements on the writable
// connection of a current record whose committed frames are still in the
// -wal file, and checks that closing that connection checkpointed nothing.
func TestOpenExistingFailureAfterWritableOpenLeavesTheRecordUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	leaveCurrentWAL(t, path)
	before := snapshotFiles(t, []string{path, path + "-wal"})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelThenBuild := func(ctx context.Context, db *sql.DB) (*Store, error) {
		cancel()
		return newStore(ctx, db)
	}

	store, err := openExisting(ctx, path, cancelThenBuild)
	if err == nil {
		_ = store.Close()
		t.Fatal("openExisting built a Store with a canceled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("openExisting error = %v, want context.Canceled", err)
	}

	requireFilesUnchanged(t, "failed open", before)
}

// leaveCheckpointedNewerWAL leaves a version-999 record as a process that
// checkpointed and truncated its -wal file and then died leaves it: an empty
// -wal file and a populated -shm file.
func leaveCheckpointedNewerWAL(t *testing.T, path string) {
	t.Helper()

	source := freshRecord(t)
	db := rawDatabase(t, source)
	defer db.Close()
	execAll(t, db,
		"INSERT INTO goose_db_version (version_id, is_applied) VALUES (999, 1)",
		"PRAGMA wal_checkpoint(TRUNCATE)",
	)
	copyFixtureFiles(t, source, path, "", "-wal", "-shm")
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() != 0 {
		t.Fatalf("write-ahead log = (%v, %v), want an empty file", info, err)
	}
}

// leaveCurrentWAL leaves a record at the schema this binary writes with a
// committed write still in the -wal file.
func leaveCurrentWAL(t *testing.T, path string) {
	t.Helper()

	source := freshRecord(t)
	db := rawDatabase(t, source)
	defer db.Close()
	execAll(t, db, "INSERT INTO machines (machine_id, name, created_at, updated_at) VALUES (zeroblob(12), 'wal-probe', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')")
	copyLiveWAL(t, source, path)
}

// snapshotFiles reads each file, recording a missing one as nil.
func snapshotFiles(t *testing.T, files []string) map[string][]byte {
	t.Helper()

	snapshot := make(map[string][]byte)
	for _, file := range files {
		content, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			snapshot[file] = nil
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		snapshot[file] = content
	}
	return snapshot
}

// requireFilesUnchanged checks each snapshotted file against its content
// and existence before the operation it names.
func requireFilesUnchanged(t *testing.T, operation string, before map[string][]byte) {
	t.Helper()

	for file, want := range before {
		got, err := os.ReadFile(file)
		switch {
		case errors.Is(err, fs.ErrNotExist) && want != nil:
			t.Errorf("%s removed %s", operation, filepath.Base(file))
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			t.Error(err)
		case want == nil:
			t.Errorf("%s created %s", operation, filepath.Base(file))
		case !bytes.Equal(want, got):
			t.Errorf("%s changed %s", operation, filepath.Base(file))
		}
	}
}

// TestOpenExistingFailureLeavesAWriteAheadLogThatAppearedDuringTheOpen opens
// a current record that has no -wal file. Once the writable connection is
// open, another connection commits a write to the -wal file and closes, as
// a writer that commits and exits during the open leaves it; then the open
// is canceled while it prepares the Store's statements. Closing the failed
// writable connection must checkpoint nothing and remove no file.
func TestOpenExistingFailureLeavesAWriteAheadLogThatAppearedDuringTheOpen(t *testing.T) {
	path := freshRecord(t)
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("write-ahead log before the open: %v, want none", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var before map[string][]byte
	commitThenCancel := func(ctx context.Context, db *sql.DB) (*Store, error) {
		writer := rawDatabase(t, path)
		execAll(t, writer, "PRAGMA user_version = 7")
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		before = snapshotFiles(t, []string{path, path + "-wal"})
		if before[path+"-wal"] == nil {
			t.Fatal("the writer left no write-ahead log")
		}

		cancel()
		return newStore(ctx, db)
	}

	store, err := openExisting(ctx, path, commitThenCancel)
	if err == nil {
		_ = store.Close()
		t.Fatal("openExisting built a Store with a canceled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("openExisting error = %v, want context.Canceled", err)
	}

	requireFilesUnchanged(t, "failed open", before)
}
