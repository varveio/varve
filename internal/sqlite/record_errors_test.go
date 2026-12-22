// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// TestRecordWriteFailurePreservesTags fails a write to the record itself
// and checks the class of the failure and that the record still holds
// what it held before the write.
func TestRecordWriteFailurePreservesTags(t *testing.T) {
	const readOnly = "it was opened only for reading, or its file is read-only"
	for _, failure := range []string{"read-only store", "read-only file", "full"} {
		t.Run(failure, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "record", "varve.db")
			store, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			id := testFilesystem(t, store)
			now := time.Now()
			registerTestPath(t, store, id, "", storage.RegisterPathInput{Tags: map[string]string{"owner": "before"}}, now)
			change := []storage.RegistrationWrite{{Path: "", Input: storage.RegisterPathInput{Tags: map[string]string{"owner": "after"}}}}

			var failed error
			var hint string
			switch failure {
			case "read-only store":
				if err := store.Close(); err != nil {
					t.Fatal(err)
				}
				reader, exists, err := OpenRead(ctx, path)
				if err != nil || !exists {
					t.Fatalf("open to read: exists=%v err=%v", exists, err)
				}
				_, failed = reader.ApplyRegistrationsAtomically(ctx, id, change, now)
				if err := reader.Close(); err != nil {
					t.Fatal(err)
				}
				hint = readOnly
			case "read-only file":
				if err := store.Close(); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, 0o444); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
				writer, err := Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
				_, failed = writer.ApplyRegistrationsAtomically(ctx, id, change, now)
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				if failed == nil {
					t.Skip("process can write a mode 0444 file")
				}
				hint = readOnly
			case "full":
				// Inline: this connection's page limit is a SQLite PRAGMA.
				if _, err := store.db.ExecContext(ctx, "PRAGMA max_page_count = 1"); err != nil {
					t.Fatal(err)
				}
				change = []storage.RegistrationWrite{{Path: "", Input: storage.RegisterPathInput{Tags: map[string]string{"owner": strings.Repeat("x", 1<<20)}}}}
				_, failed = store.ApplyRegistrationsAtomically(ctx, id, change, now)
				var sqliteErr *driver.Error
				if !errors.As(failed, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_FULL {
					t.Fatalf("expected SQLITE_FULL, got %v", failed)
				}
				hint = "full"
				if err := store.Close(); err != nil {
					t.Fatal(err)
				}
			}

			var portable *apierr.Error
			if !errors.As(failed, &portable) || portable.Code() != apierr.CodeUnavailable || !strings.Contains(portable.Message(), hint) {
				t.Errorf("expected UNAVAILABLE mentioning %q, got %v", hint, failed)
			}
			if !apierr.IsRecordFailure(failed) {
				t.Errorf("apierr.IsRecordFailure(%v) = false", failed)
			}
			var sqliteErr *driver.Error
			if !errors.As(failed, &sqliteErr) {
				t.Errorf("the SQLite error is not kept: %v", failed)
			}

			reopened, exists, err := OpenRead(ctx, path)
			if err != nil || !exists {
				t.Fatalf("reopen: exists=%v err=%v", exists, err)
			}
			defer reopened.Close()
			tags, err := reopened.ListTagsForPaths(ctx, id.Owner(), []string{""})
			if err != nil || len(tags) != 1 || tags[0] != (storage.TagRecord{Key: "owner", Value: "before"}) {
				t.Fatalf("reopened tags = %v, err = %v", tags, err)
			}
		})
	}
}

// TestOpenExistingUnreadableRecord opens a record whose file the process
// may not read: a failure of the record, not a fault in varve.
func TestOpenExistingUnreadableRecord(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "record")
	path := filepath.Join(dir, "varve.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	testtemp.Unreadable(t, path)

	opened, err := OpenExisting(ctx, path)
	if err == nil {
		_ = opened.Close()
		t.Fatal("record opened despite the verified read denial")
	}

	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeUnavailable || !strings.Contains(portable.Message(), dir) {
		t.Errorf("expected UNAVAILABLE naming %s, got %v", dir, err)
	}
	var sqliteErr *driver.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_CANTOPEN {
		t.Errorf("expected SQLITE_CANTOPEN kept, got %v", err)
	}
}

// TestClassifyRecordErrorFromTheSystem classifies a failure the operating
// system reports under SQLite.
func TestClassifyRecordErrorFromTheSystem(t *testing.T) {
	folder := filepath.FromSlash("/records/home")
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{syscall.EIO, "the disk holding the record may be full or failing"},
		{syscall.EROFS, "check that the record folder " + folder + " is accessible and writable"},
	} {
		err := classifyRecordError(fmt.Errorf("write the record: %w", tc.cause), filepath.Join(folder, "varve.db"))

		var portable *apierr.Error
		if !errors.As(err, &portable) || portable.Code() != apierr.CodeUnavailable || portable.Message() != tc.want {
			t.Errorf("%v: expected UNAVAILABLE %q, got %v", tc.cause, tc.want, err)
		}
		if !errors.Is(err, tc.cause) || !apierr.IsRecordFailure(err) {
			t.Errorf("%v: identity lost in %v", tc.cause, err)
		}
	}
}

// TestClassifyRecordErrorFromSQLiteIO fails the commit of a rollback
// journal that cannot be deleted, which SQLite reports as SQLITE_IOERR.
func TestClassifyRecordErrorFromSQLiteIO(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "record")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "io.db")+"?_pragma=journal_mode(DELETE)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	if _, err := conn.ExecContext(ctx, "CREATE TABLE t (v INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, "INSERT INTO t VALUES (1)"); err != nil {
		t.Fatal(err)
	}

	// The journal is open; a folder that refuses its removal fails the commit.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, failed := conn.ExecContext(ctx, "COMMIT")
	if failed == nil {
		t.Skip("process can remove a file from a mode 0500 folder")
	}
	var sqliteErr *driver.Error
	if !errors.As(failed, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_IOERR {
		t.Fatalf("expected SQLITE_IOERR, got %v", failed)
	}

	err = classify(failed)
	var portable *apierr.Error
	const want = "the disk holding the record may be full or failing"
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeUnavailable || portable.Message() != want {
		t.Errorf("expected UNAVAILABLE %q, got %v", want, err)
	}
	if !errors.As(err, &sqliteErr) || !apierr.IsRecordFailure(err) {
		t.Errorf("identity lost in %v", err)
	}
}
