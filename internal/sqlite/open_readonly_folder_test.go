// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestOpenReadInReadOnlyFolderSucceedsWhenCheckpointed opens a closed,
// checkpointed record whose folder refuses file creation: OpenRead serves
// reads without creating -wal or -shm sidecars.
func TestOpenReadInReadOnlyFolderSucceedsWhenCheckpointed(t *testing.T) {
	ctx := context.Background()
	path := freshRecord(t)

	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	addTestBucket(t, store, storage.BucketRecord{
		ID:           extid.Payload{1},
		Slug:         "ro-bucket",
		Provider:     storage.BucketProviderS3,
		Namespace:    "aws",
		Name:         "ro-bucket",
		Region:       stringPointer("us-east-1"),
		UsePathStyle: boolPointer(false),
		Anonymous:    true,
		LiveListing:  true,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s beside a closed record: %v, want none", filepath.Base(path)+suffix, err)
		}
	}

	denyCreatingFiles(t, filepath.Dir(path))

	reader, exists, err := OpenRead(ctx, path)
	if err != nil || !exists || reader == nil {
		t.Fatalf("OpenRead in read-only folder = (%v, %v, %v), want open store", reader, exists, err)
	}
	snapshotDir := reader.cleanupDir
	if snapshotDir == "" {
		_ = reader.Close()
		t.Fatal("expected OpenRead in read-only folder to open a private snapshot copy")
	}

	resources, err := reader.ListResources(ctx)
	if err != nil {
		_ = reader.Close()
		t.Fatalf("ListResources from read-only folder: %v", err)
	}
	if len(resources) != 1 || resources[0].Bucket == nil || resources[0].Bucket.Slug != "ro-bucket" {
		_ = reader.Close()
		t.Fatalf("ListResources = %+v, want single ro-bucket", resources)
	}

	if err := reader.Close(); err != nil {
		t.Fatalf("Close read-only snapshot store: %v", err)
	}
	if _, err := os.Stat(snapshotDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("snapshot folder %s still exists after Close: %v", snapshotDir, err)
	}

	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("OpenRead in read-only folder left %s: %v", filepath.Base(path)+suffix, err)
		}
	}
}

// TestOpenReadInReadOnlyFolderIsolatesConcurrentWriter verifies that if a
// writer later makes the folder writable, commits a new bucket, and closes
// (checkpointing back into varve.db), an already-open read-only snapshot
// store stays consistent on its private copy rather than tearing pages.
func TestOpenReadInReadOnlyFolderIsolatesConcurrentWriter(t *testing.T) {
	ctx := context.Background()
	path := freshRecord(t)
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	addTestBucket(t, store, storage.BucketRecord{
		ID:           extid.Payload{10},
		Slug:         "first-bucket",
		Provider:     storage.BucketProviderS3,
		Namespace:    "aws",
		Name:         "first-bucket",
		Region:       stringPointer("us-east-1"),
		UsePathStyle: boolPointer(false),
		Anonymous:    true,
		LiveListing:  true,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Dir(path)
	denyCreatingFiles(t, dir)

	reader, exists, err := OpenRead(ctx, path)
	if err != nil || !exists || reader == nil {
		t.Fatalf("OpenRead in read-only folder = (%v, %v, %v)", reader, exists, err)
	}
	defer func() { _ = reader.Close() }()

	// Restore write permission and commit + checkpoint another bucket.
	if err := allowCreatingFiles(dir); err != nil {
		t.Fatal(err)
	}
	writer, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	addTestBucket(t, writer, storage.BucketRecord{
		ID:           extid.Payload{11},
		Slug:         "second-bucket",
		Provider:     storage.BucketProviderS3,
		Namespace:    "aws",
		Name:         "second-bucket",
		Region:       stringPointer("us-east-1"),
		UsePathStyle: boolPointer(false),
		Anonymous:    true,
		LiveListing:  true,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	// Reader stays valid and sees its clean pre-write snapshot.
	resources, err := reader.ListResources(ctx)
	if err != nil {
		t.Fatalf("ListResources after concurrent writer checkpoint: %v", err)
	}
	if len(resources) != 1 || resources[0].Bucket == nil || resources[0].Bucket.Slug != "first-bucket" {
		t.Fatalf("snapshot ListResources = %+v, want only first-bucket", resources)
	}
}

// TestOpenReadInReadOnlyFolderRefusesAWriteDuringTheCopy has another
// process rewrite the record's tags, checkpoint and close once half of the
// record is copied, and puts the record's modification time back, as a write
// within the clock's resolution leaves it. The record keeps its size, so
// nothing about the file itself shows that the copy mixes the two states:
// the read must be refused. It sets a hook inside the copy, since no
// exported identifier can order a write between two parts of it.
func TestOpenReadInReadOnlyFolderRefusesAWriteDuringTheCopy(t *testing.T) {
	if path := os.Getenv("VARVE_COPY_WRITER_PATH"); path != "" {
		rewriteTags(t, path, "after")
		return
	}

	path := taggedRecord(t, "before")
	folder := filepath.Dir(path)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	t.Setenv("TMP", temporary)
	denyCreatingFiles(t, folder)

	const part = 32 * 1024
	half, parts := int(info.Size()/part/2), 0
	recordCopying = func() {
		if parts++; parts != half {
			return
		}
		if err := allowCreatingFiles(folder); err != nil {
			t.Error(err)
		}
		command := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
		command.Env = append(os.Environ(), "VARVE_COPY_WRITER_PATH="+path)
		if output, err := command.CombinedOutput(); err != nil {
			t.Errorf("writer: %v\n%s", err, output)
		}
		if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { recordCopying = nil })

	reader, _, err := OpenRead(t.Context(), path)
	if parts < half {
		t.Fatalf("the record was copied in %d parts, want the write after part %d", parts, half)
	}
	if after, err := os.Stat(path); err != nil || after.Size() != info.Size() {
		t.Fatalf("record after the write = (%v, %v), want its size unchanged at %d", after, err, info.Size())
	}
	if reader != nil {
		t.Errorf("OpenRead during a write served tags %v, want a refusal", tagValues(t, reader))
		_ = reader.Close()
	} else {
		wantUnavailable(t, err, "store is busy")
	}
	if left, err := os.ReadDir(temporary); err != nil || len(left) != 0 {
		t.Errorf("temporary folder after OpenRead = (%v, %v), want it empty", left, err)
	}

	recordCopying = nil
	again, _, err := OpenRead(t.Context(), path)
	if err != nil {
		t.Fatalf("OpenRead after the write: %v", err)
	}
	defer again.Close()
	if got := tagValues(t, again); !maps.Equal(got, map[string]int{"after": taggedPaths}) {
		t.Errorf("tags after the write = %v, want every one of the write", got)
	}
}

// TestSnapshotCopyRefusesALockedRecord copies a record that another process
// holds the EXCLUSIVE lock of, as the checkpoint of a closing writer does
// while it changes the database and before it removes its -wal file. It calls
// the copy itself: OpenRead reaches it only when that lock falls between its
// ordinary read and the copy.
func TestSnapshotCopyRefusesALockedRecord(t *testing.T) {
	if path := os.Getenv("VARVE_COPY_LOCKER_PATH"); path != "" {
		db := rollbackDatabase(t, path)
		defer db.Close()
		execAll(t, db, "BEGIN EXCLUSIVE")
		_, _ = os.Stdout.WriteString("locked\n")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}

	path := freshRecord(t)
	db := rawDatabase(t, path)
	execAll(t, db, "PRAGMA journal_mode = DELETE")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	command := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	command.Env = append(os.Environ(), "VARVE_COPY_LOCKER_PATH="+path)
	release, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = release.Close()
		_, _ = io.Copy(io.Discard, output)
		if err := command.Wait(); err != nil {
			t.Errorf("locker: %v", err)
		}
	}()
	line := make([]byte, len("locked\n"))
	if _, err := io.ReadFull(output, line); err != nil || string(line) != "locked\n" {
		t.Fatalf("locker printed %q, %v; want locked", line, err)
	}

	dir, _, err := copyCheckpointedRecord(t.Context(), path)
	if err == nil {
		_ = os.RemoveAll(dir)
	}
	wantUnavailable(t, err, "store is busy")
}

// TestSnapshotCopyNamesTheTemporaryFolder copies a record where the
// temporary folder cannot take the copy: the refusal names that folder, not
// the record's, and says so to the CLI, which then does not advise another
// record folder. It calls the copy itself, so that it runs as root too.
func TestSnapshotCopyNamesTheTemporaryFolder(t *testing.T) {
	path := freshRecord(t)
	for _, tc := range []struct {
		name  string
		cause error
		// leave returns a temporary folder that cannot take the copy.
		leave func(t *testing.T) string
	}{
		{"missing", fs.ErrNotExist, func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing") }},
		{"full", syscall.ENOSPC, fullFolder},
	} {
		t.Run(tc.name, func(t *testing.T) {
			temporary := tc.leave(t)
			t.Setenv("TMPDIR", temporary)
			t.Setenv("TMP", temporary)

			dir, _, err := copyCheckpointedRecord(t.Context(), path)
			if err == nil {
				_ = os.RemoveAll(dir)
			}
			var refusal *apierr.Error
			want := "check that the temporary folder " + temporary + " is writable and has room for a copy of the record"
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeUnavailable || refusal.Message() != want {
				t.Errorf("copy = %v, want %s %q", err, apierr.CodeUnavailable, want)
			}
			var folder interface{ TemporaryFolder() bool }
			if !errors.Is(err, tc.cause) || !errors.As(err, &folder) || !folder.TemporaryFolder() {
				t.Errorf("copy = %v, want %v kept as a failure of the temporary folder", err, tc.cause)
			}
		})
	}
}

// taggedPaths is how many paths taggedRecord registers.
const taggedPaths = 64

// taggedRecord returns a closed, checkpointed record whose paths each carry
// one tag of several pages that starts with state (tagValues).
func taggedRecord(t *testing.T, state string) string {
	t.Helper()

	path := freshRecord(t)
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	id := testFilesystem(t, store)
	for i := range taggedPaths {
		tags := map[string]string{"state": tagValue(state)}
		registerTestPath(t, store, id, fmt.Sprintf("runs/%02d", i), storage.RegisterPathInput{Tags: tags}, time.Now())
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// tagValue is state, padded to the same length for every state.
func tagValue(state string) string {
	return state + strings.Repeat(".", 9000-len(state))
}

// rewriteTags gives every tag of the record's paths state in one
// transaction and moves the write-ahead log into the database.
func rewriteTags(t *testing.T, path, state string) {
	t.Helper()

	db := rawDatabase(t, path)
	if _, err := db.Exec("UPDATE path_tags SET value = ? WHERE key = 'state'", tagValue(state)); err != nil {
		t.Fatal(err)
	}
	execAll(t, db, "PRAGMA wal_checkpoint(TRUNCATE)")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// tagValues counts the states of the tags of taggedRecord's paths.
func tagValues(t *testing.T, store *Store) map[string]int {
	t.Helper()

	rows, err := store.db.Query("SELECT rtrim(value, '.'), count(*) FROM path_tags WHERE key = 'state' GROUP BY value")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	states := make(map[string]int)
	for rows.Next() {
		var state string
		var count int
		if err := rows.Scan(&state, &count); err != nil {
			t.Fatal(err)
		}
		states[state] += count
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return states
}

// TestOpenReadInReadOnlyFolderRefusesARecordNotAtRest leaves a current
// record as a writer that died leaves it, so that its database file alone is
// not its last committed state, in a folder where SQLite cannot recover it.
// Each case passes if OpenRead copies nothing; it catches a copy that drops
// the check it names, which would serve the wrong rows without an error.
func TestOpenReadInReadOnlyFolderRefusesARecordNotAtRest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		leave func(t *testing.T, db *sql.DB, source, path string)
	}{
		{
			// Without the check of -wal, the copy lacks a committed write.
			name: "committed frames and no -shm",
			leave: func(t *testing.T, db *sql.DB, source, path string) {
				execAll(t, db, "UPDATE path_tags SET value = 'committed'")
				copyFixtureFiles(t, source, path, "", "-wal")
				if len(readFixtureFile(t, path+"-wal")) == 0 {
					t.Fatal("the write-ahead log holds no frames")
				}
			},
		},
		{
			// With a check of frames alone, the copy takes for unused a log
			// that a live writer has just checkpointed.
			name: "empty -wal and no -shm",
			leave: func(t *testing.T, db *sql.DB, source, path string) {
				execAll(t, db, "PRAGMA wal_checkpoint(TRUNCATE)")
				copyFixtureFiles(t, source, path, "", "-wal")
				if size := len(readFixtureFile(t, path+"-wal")); size != 0 {
					t.Fatalf("the write-ahead log holds %d bytes after its checkpoint, want 0", size)
				}
			},
		},
		{
			// Without the check of -journal, the copy holds pages of a
			// transaction that never committed.
			name: "hot rollback journal",
			leave: func(t *testing.T, db *sql.DB, source, path string) {
				committed := readFixtureFile(t, source)
				// A small cache spills dirty pages into the database.
				execAll(t, db,
					"PRAGMA journal_mode = DELETE",
					"PRAGMA cache_size = 5",
					"BEGIN IMMEDIATE",
					"UPDATE path_tags SET value = replace(value, '.', '!')",
				)
				copyFixtureFiles(t, source, path, "", "-journal")
				if !bytes.Contains(readFixtureFile(t, path), []byte("before!!!")) || bytes.Contains(committed, []byte("before!!!")) {
					t.Fatal("the database holds no uncommitted page")
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := taggedRecord(t, "before")
			db := rawDatabase(t, source)
			defer db.Close()
			folder := t.TempDir()
			path := filepath.Join(folder, "varve.db")
			tc.leave(t, db, source, path)
			before := snapshotFiles(t, []string{path, path + "-wal", path + "-shm", path + "-journal"})
			denyCreatingFiles(t, folder)

			reader, exists, err := OpenRead(t.Context(), path)
			if reader != nil {
				_ = reader.Close()
			}
			if reader != nil || !exists {
				t.Fatalf("OpenRead = (%v, %v, %v), want a refusal", reader, exists, err)
			}
			wantUnavailable(t, err, "check that the record folder "+folder+" is accessible and writable")
			requireFilesUnchanged(t, "refusal", before)
		})
	}
}

// TestOpenReadInReadOnlyFolderRefusesOlderSchema refuses a version 1 record
// in a read-only folder, because OpenRead cannot migrate it in place: in
// rollback mode, which the ordinary read opens, and in WAL mode, which only
// the snapshot copy opens. The refusal keeps the folder's permission error,
// by which the CLI adds its step for an unwritable record.
func TestOpenReadInReadOnlyFolderRefusesOlderSchema(t *testing.T) {
	for _, tc := range []struct {
		name  string
		leave func(t *testing.T, path string)
	}{
		{name: "rollback with existing migrate lock", leave: func(t *testing.T, path string) {
			if err := os.WriteFile(path+".migrate.lock", nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "WAL mode through the snapshot copy", leave: func(t *testing.T, path string) {
			if err := rawDatabase(t, path).Close(); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := seededVersionOneRecord(t)
			tc.leave(t, path)
			denyCreatingFiles(t, filepath.Dir(path))
			before := snapshotFiles(t, []string{path, path + "-wal", path + "-shm", path + "-journal"})

			reader, exists, err := OpenRead(t.Context(), path)
			if reader != nil {
				_ = reader.Close()
			}
			if reader != nil || !exists {
				t.Fatalf("OpenRead = (%v, %v, %v), want a refusal", reader, exists, err)
			}
			wantUnavailable(t, err, "at schema version 1, and its folder cannot be written to upgrade it. Run varve status once where its folder is writable")
			if !errors.Is(err, fs.ErrPermission) {
				t.Errorf("OpenRead = %v, want fs.ErrPermission kept", err)
			}
			requireFilesUnchanged(t, "refusal", before)
		})
	}
}
