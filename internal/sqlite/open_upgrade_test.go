// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

// TestOpenUpgradesAnOlderRecord opens a version 1 record holding a
// canceled inventory and its tagged folder, by Open and by OpenRead: the
// open upgrades it in place to the latest version, respelling both and
// leaving it in WAL mode, and reports the upgrade, and a second open finds
// nothing to upgrade.
func TestOpenUpgradesAnOlderRecord(t *testing.T) {
	for _, opening := range recordOpens {
		t.Run(opening.name, func(t *testing.T) {
			ctx := context.Background()
			path := seededVersionOneRecord(t)

			store, err := opening.open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if from, to, ok := store.Upgraded(); !ok || from != 1 || to != latestSchemaVersion {
				t.Errorf("Upgraded() = (%d, %d, %t), want (1, %d, true)", from, to, ok, latestSchemaVersion)
			}
			assertPragma(t, store.db, "journal_mode", "wal")
			got := queryLines(t, store.db, "SELECT status FROM inventories UNION ALL SELECT value FROM path_tags")
			if want := []string{"canceled", "canceled"}; !slices.Equal(got, want) {
				t.Errorf("status and tag = %q, want %q", got, want)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			assertSchemaVersion(t, path, latestSchemaVersion)

			store, err = opening.open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, ok := store.Upgraded(); ok {
				t.Error("a second open reported an upgrade")
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestOpenReappliesMigrationTwo opens a record that migration 2 rebuilt
// but whose version table still says 1, as a process that stops between
// the migration's COMMIT and its version row leaves it: the open applies
// the migration again and leaves the record at the latest version with
// the same schema and rows.
func TestOpenReappliesMigrationTwo(t *testing.T) {
	for _, opening := range recordOpens {
		t.Run(opening.name, func(t *testing.T) {
			ctx := context.Background()
			path := seededVersionOneRecord(t)
			store, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}

			const rows = "SELECT inventory_pk || ' ' || status || ' ' || hex(id) FROM inventories UNION ALL SELECT path || ' ' || key || ' ' || value FROM path_tags"
			db := rawDatabase(t, path)
			before := queryLines(t, db, rows)
			execAll(t, db, "DELETE FROM goose_db_version WHERE version_id = 2")
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			schema := schemaOf(t, path)

			store, err = opening.open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			got := queryLines(t, store.db, rows)
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, before) {
				t.Errorf("rows = %q, want %q", got, before)
			}
			if got := schemaOf(t, path); !slices.Equal(got, schema) {
				t.Errorf("schema =\n%q\nwant\n%q", got, schema)
			}
			assertSchemaVersion(t, path, latestSchemaVersion)
		})
	}
}

// TestConcurrentOpensUpgradeOnce starts eight opens of one version 1
// record at once: the migration lock lets one upgrade it, and every open
// gets the upgraded record.
func TestConcurrentOpensUpgradeOnce(t *testing.T) {
	path := seededVersionOneRecord(t)

	start := make(chan struct{})
	var opened sync.WaitGroup
	var upgrades atomic.Int32
	errs := make(chan error, 8)
	for i := range 8 {
		opened.Go(func() {
			<-start
			store, err := recordOpens[i%len(recordOpens)].open(context.Background(), path)
			if err == nil {
				if _, _, ok := store.Upgraded(); ok {
					upgrades.Add(1)
				}
				err = store.Close()
			}
			errs <- err
		})
	}
	close(start)
	opened.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if got := upgrades.Load(); got != 1 {
		t.Errorf("opens that upgraded = %d, want 1", got)
	}
	assertSchemaVersion(t, path, latestSchemaVersion)
}

// TestOpenReadOnlyRefusesAnOlderRecord checks that a read-only open
// refuses a version 1 record as unavailable, saying how to upgrade it, and
// leaves its files byte-identical, and that OpenExisting, which applies no
// migration, refuses it too.
func TestOpenReadOnlyRefusesAnOlderRecord(t *testing.T) {
	path := seededVersionOneRecord(t)
	before := snapshotFiles(t, []string{path, path + "-wal", path + "-shm", path + "-journal"})

	store, exists, err := OpenReadOnly(context.Background(), path)
	if store != nil {
		store.Close()
	}
	wantUnavailable(t, err, "Run varve status once, or varve serve without --read-only")
	if !exists {
		t.Error("OpenReadOnly reported no record")
	}
	requireFilesUnchanged(t, "read-only refusal", before)

	if store, err := OpenExisting(context.Background(), path); err == nil {
		store.Close()
		t.Error("OpenExisting opened a version 1 record")
	}
	assertSchemaVersion(t, path, 1)
}

// seededVersionOneRecord makes a closed version 1 record holding one
// inventory stored as `cancelled`, whose registered folder is tagged with
// its status.
func seededVersionOneRecord(t *testing.T) string {
	t.Helper()

	path, db := versionOneRecord(t)
	execAll(t, db,
		"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (1, randomblob(12), 'bucket', 'bucket', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z')",
		"INSERT INTO inventories (id, storage_pk, status, ownership, requested_at, attempt, auth_mode) VALUES (randomblob(12), 1, 'cancelled', 'managed', '2026-11-19T12:00:00Z', 1, 'signed')",
		"INSERT INTO paths (storage_pk, path, updated_at, registered_at) VALUES (1, 'folder', '2026-11-19T12:00:00Z', '2026-11-19T12:00:00Z')",
		"INSERT INTO path_tags (storage_pk, path, key, value) VALUES (1, 'folder', 'varve.inventory_status', 'cancelled')",
		"PRAGMA journal_mode = DELETE",
	)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func wantUnavailable(t *testing.T, err error, message string) {
	t.Helper()

	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || !strings.Contains(err.Error(), message) {
		t.Fatalf("open = %v, want %s containing %q", err, apierr.CodeUnavailable, message)
	}
}
