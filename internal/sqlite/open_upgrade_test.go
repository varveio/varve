// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

// TestOpenUpgradesAnOlderRecord opens a version 1 record holding a
// canceled inventory and its tagged folder, by Open and by OpenRead: the
// open upgrades it in place to version 2, respelling both, says so once,
// and a second open finds nothing to upgrade.
func TestOpenUpgradesAnOlderRecord(t *testing.T) {
	for _, opening := range recordOpens {
		t.Run(opening.name, func(t *testing.T) {
			ctx := context.Background()
			path := seededVersionOneRecord(t)
			upgrades := countUpgrades(t)

			store, err := opening.open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			got := queryLines(t, store.db, "SELECT status FROM inventories UNION ALL SELECT value FROM path_tags")
			if want := []string{"canceled", "canceled"}; !slices.Equal(got, want) {
				t.Errorf("status and tag = %q, want %q", got, want)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			assertSchemaVersion(t, path, 2)

			store, err = opening.open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			if got := upgrades(); !slices.Equal(got, []string{"1 to 2"}) {
				t.Errorf("upgrades = %q, want one from 1 to 2", got)
			}
		})
	}
}

// TestConcurrentOpensUpgradeOnce starts eight opens of one version 1
// record at once: the migration lock lets one upgrade it, and every open
// gets the upgraded record.
func TestConcurrentOpensUpgradeOnce(t *testing.T) {
	path := seededVersionOneRecord(t)
	upgrades := countUpgrades(t)

	start := make(chan struct{})
	var opened sync.WaitGroup
	failures := make(chan error, 8)
	for i := range 8 {
		opened.Go(func() {
			<-start
			store, err := recordOpens[i%len(recordOpens)].open(context.Background(), path)
			if err == nil {
				err = store.Close()
			}
			failures <- err
		})
	}
	close(start)
	opened.Wait()
	close(failures)

	for err := range failures {
		if err != nil {
			t.Error(err)
		}
	}
	if got := upgrades(); !slices.Equal(got, []string{"1 to 2"}) {
		t.Errorf("upgrades = %q, want one from 1 to 2", got)
	}
	assertSchemaVersion(t, path, 2)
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
	wantUnavailable(t, err, "Run a varve command without --read-only once")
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

// TestOpensRefuseANewerRecordAsUnavailable checks that every open refuses
// a record a newer Varve wrote as unavailable, not as a fault.
func TestOpensRefuseANewerRecordAsUnavailable(t *testing.T) {
	path := freshRecord(t)
	db := rawDatabase(t, path)
	execAll(t, db, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (3, 1)")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	opens := append(recordOpens,
		recordOpen{name: "OpenExisting", open: OpenExisting},
		recordOpen{name: "OpenReadOnly", open: func(ctx context.Context, path string) (*Store, error) {
			store, _, err := OpenReadOnly(ctx, path)
			return store, err
		}},
	)
	for _, opening := range opens {
		t.Run(opening.name, func(t *testing.T) {
			store, err := opening.open(context.Background(), path)
			if store != nil {
				store.Close()
			}
			wantUnavailable(t, err, "schema version 3 is newer than supported version 2")
		})
	}
	assertSchemaVersion(t, path, 3)
}

// seededVersionOneRecord makes a closed version 1 record holding one
// cancelled inventory, whose registered folder is tagged with its status.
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

// countUpgrades records each upgrade RecordUpgraded reports until the test
// ends, and returns what it has recorded.
func countUpgrades(t *testing.T) func() []string {
	t.Helper()

	var mu sync.Mutex
	var upgrades []string
	previous := RecordUpgraded
	RecordUpgraded = func(from, to int64) {
		mu.Lock()
		defer mu.Unlock()
		upgrades = append(upgrades, fmt.Sprintf("%d to %d", from, to))
	}
	t.Cleanup(func() { RecordUpgraded = previous })

	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(upgrades)
	}
}

func wantUnavailable(t *testing.T, err error, message string) {
	t.Helper()

	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || !strings.Contains(err.Error(), message) {
		t.Fatalf("open = %v, want %s containing %q", err, apierr.CodeUnavailable, message)
	}
}
