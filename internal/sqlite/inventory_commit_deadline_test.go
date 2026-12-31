// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestACommitIsNotWrittenPastItsContext ends the context while the
// write waits, for this process's connection and for another's write lock.
func TestACommitIsNotWrittenPastItsContext(t *testing.T) {
	for _, waits := range []string{"the connection", "the write lock"} {
		t.Run(waits, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "varve.db")
			store, err := Open(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			id := testFilesystem(t, store)
			holder := store.db
			if waits == "the write lock" {
				if holder, err = sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_txlock=immediate"); err != nil {
					t.Fatal(err)
				}
				defer holder.Close()
			}
			held, err := holder.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer stop()
			_, _, err = store.InsertCommit(ctx, storage.PendingCommit{
				ID: extid.Payload{7}, StorageID: id, RequestedAt: time.Now(), Origin: storage.OriginImported, CommitKey: strings.Repeat("b", 64), ManifestSHA256: strings.Repeat("a", 64),
			})
			var coded *apierr.Error
			if !errors.Is(err, context.DeadlineExceeded) || errors.As(err, &coded) {
				t.Errorf("InsertCommit = %v, want the context's error and no code", err)
			}
			if err := held.Rollback(); err != nil {
				t.Fatal(err)
			}
			if rows := queryLines(t, store.db, "SELECT count(*) FROM inventories"); len(rows) != 1 || rows[0] != "0" {
				t.Errorf("there are %q inventories, want none", rows)
			}
		})
	}
}
