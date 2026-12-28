// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestMigrate00001To00002PopulatedAndIdempotent(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade.db")

	// Seed a schema version 1 database using goose up to version 1.
	raw, err := openDatabase(ctx, writableDataSourceName(dbPath, "rwc"), "database")
	if err != nil {
		t.Fatal(err)
	}
	migrationFiles, err := fs.Sub(migrations, "migrations")
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, migrationFiles)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 1); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}

	now := "2026-12-28T12:00:00.000000000Z"
	machineID := extid.Payload{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 1}
	localFSID := extid.Payload{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 2}
	bucketID := extid.Payload{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 3}
	invID := extid.Payload{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 4}
	manifest := strings.Repeat("a", 64)

	seedStmts := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO machines (machine_pk, machine_id, name, tags, created_at, updated_at) VALUES (1, ?, 'devbox', '{}', ?, ?)`, []any{machineID[:], now, now}},
		{`INSERT INTO record_machine (singleton, machine_pk) VALUES (1, 1)`, nil},
		{`INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, declared_locator, current_locator, created_at, updated_at, machine_pk) VALUES (1, ?, 'work', 'filesystem', 'file:///srv/work', 'file:///srv/work', ?, ?, 1)`, []any{localFSID[:], now, now}},
		{`INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (2, ?, 'archive', 'bucket', ?, ?)`, []any{bucketID[:], now, now}},
		{`INSERT INTO bucket_bindings (storage_pk, provider, namespace, bucket_name, settings, reader) VALUES (2, 's3', '', 'example-archive', '{}', 'server')`, nil},
		{`INSERT INTO paths (path_pk, storage_pk, path, description, registered_at, updated_at) VALUES (1, 1, 'datasets', 'local datasets', ?, ?)`, []any{now, now}},
		{`INSERT INTO path_tags (path_pk, key, value) VALUES (1, 'team', 'data')`, nil},
		{`INSERT INTO inventories (inventory_pk, inventory_id, storage_pk, status, imported_at, ownership, location, manifest_sha256, coverage, observed_from, observed_through, origin) VALUES (1, ?, 2, 'completed', ?, 'external', 'file:///tmp/inv', ?, 'full', ?, ?, 'imported')`, []any{invID[:], now, manifest, now, now}},
		{`INSERT INTO inventory_handles (storage_pk, inventory_pk, location, published_at, manifest_sha256, attached_at) VALUES (2, 1, 'file:///tmp/inv', ?, ?, ?)`, []any{now, manifest, now}},
	}
	for _, stmt := range seedStmts {
		if _, err := raw.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			_ = raw.Close()
			t.Fatalf("seed %q: %v", stmt.query, err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	// Opening through sqlite.Open upgrades v1 -> v2 in place.
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open upgrade 00001 -> 00002: %v", err)
	}
	defer store.Close()

	// Verify foreign key and integrity checks are clean.
	assertIntegrityClean(t, store.db)

	// Existing rows survived intact.
	filesystems, err := store.ListFilesystems(ctx)
	if err != nil || len(filesystems) != 1 || filesystems[0].ID != localFSID || filesystems[0].IsRemote() {
		t.Fatalf("ListFilesystems after upgrade = %+v, err=%v", filesystems, err)
	}
	buckets, err := store.ListBuckets(ctx)
	if err != nil || len(buckets) != 1 || buckets[0].ID != bucketID {
		t.Fatalf("ListBuckets after upgrade = %+v, err=%v", buckets, err)
	}
	pathRec, err := store.GetRegisteredPath(ctx, extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: localFSID}}.Owner(), "datasets")
	if err != nil || pathRec.Path != "datasets" {
		t.Fatalf("GetRegisteredPath after upgrade = %+v, err=%v", pathRec, err)
	}
	handle, attached, err := store.GetInventoryHandle(ctx, extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: bucketID}})
	if err != nil || !attached || handle.ManifestSHA256 != manifest {
		t.Fatalf("GetInventoryHandle after upgrade = (%+v, %v, %v)", handle, attached, err)
	}

	// Verify recreated triggers still enforce machine/slug uniqueness and registration_generation.
	collidingMachine := extid.Payload{9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO machines (machine_id, name, tags, created_at, updated_at) VALUES (?, 'work', '{}', ?, ?)`, collidingMachine[:], now, now); err == nil {
		t.Fatal("machines_name_insert trigger did not reject machine colliding with storage slug")
	}
	var genBefore int64
	if err := store.db.QueryRowContext(ctx, `SELECT registration_generation FROM storage_resources WHERE storage_pk = 1`).Scan(&genBefore); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO paths (storage_pk, path, registered_at, updated_at) VALUES (1, 'extra', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	var genAfter int64
	if err := store.db.QueryRowContext(ctx, `SELECT registration_generation FROM storage_resources WHERE storage_pk = 1`).Scan(&genAfter); err != nil {
		t.Fatal(err)
	}
	if genAfter != genBefore+1 {
		t.Fatalf("paths_registration_insert trigger did not bump registration_generation: %d -> %d", genBefore, genAfter)
	}

	// Insert remote filesystems (hdfs + external) and verify idempotency and CHECK constraints.
	hdfsID := extid.Payload{2, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 1}
	slugAnalytics := "analytics"
	t1 := time.Date(2026, 12, 28, 12, 1, 0, 0, time.UTC)
	hdfsRes, created, err := store.AddRemoteFilesystem(ctx, storage.RemoteFilesystemAddition{
		Record: storage.FilesystemRecord{
			ID:                 hdfsID,
			Slug:               &slugAnalytics,
			LiveListing:        true,
			InventoryRetention: storage.RetentionTwo,
			Remote: &storage.RemoteFilesystemBinding{
				Protocol: "hdfs",
				URI:      "hdfs://analytics",
				Reader:   storage.ReaderServer,
			},
			CreatedAt: t1,
			UpdatedAt: t1,
		},
	})
	if err != nil || !created || hdfsRes.Filesystem == nil || !hdfsRes.Filesystem.IsRemote() || hdfsRes.Filesystem.Remote.URI != "hdfs://analytics" {
		t.Fatalf("AddRemoteFilesystem(hdfs) = (%+v, %v, %v)", hdfsRes, created, err)
	}
	// Repeated add on same (protocol, uri) returns existing row without creating a second.
	t2 := time.Date(2026, 12, 28, 12, 2, 0, 0, time.UTC)
	hdfsAgain, createdAgain, err := store.AddRemoteFilesystem(ctx, storage.RemoteFilesystemAddition{
		Record: storage.FilesystemRecord{
			ID:                 extid.Payload{2, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 9},
			Slug:               &slugAnalytics,
			LiveListing:        true,
			InventoryRetention: storage.RetentionTwo,
			Remote: &storage.RemoteFilesystemBinding{
				Protocol: "hdfs",
				URI:      "hdfs://analytics",
				Reader:   storage.ReaderServer,
			},
			CreatedAt: t2,
			UpdatedAt: t2,
		},
	})
	if err != nil || createdAgain || hdfsAgain.Filesystem.ID != hdfsID {
		t.Fatalf("repeat AddRemoteFilesystem(hdfs) = (%+v, %v, %v)", hdfsAgain, createdAgain, err)
	}

	// CHECK constraints reject malformed remote filesystem rows.
	badID := extid.Payload{3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 1}
	badRows := []struct {
		name string
		sql  string
	}{
		{"missing slug", `INSERT INTO storage_resources (storage_id, slug, resource_kind, created_at, updated_at) VALUES (?, NULL, 'filesystem', ?, ?)`},
		{"non-null locator", `INSERT INTO storage_resources (storage_id, slug, resource_kind, declared_locator, current_locator, created_at, updated_at) VALUES (?, 'bad-loc', 'filesystem', 'file:///a', 'file:///a', ?, ?)`},
		{"marker_expected=1", `INSERT INTO storage_resources (storage_id, slug, resource_kind, marker_expected, created_at, updated_at) VALUES (?, 'bad-mark', 'filesystem', 1, ?, ?)`},
		{"volume_id set", `INSERT INTO storage_resources (storage_id, slug, resource_kind, volume_id_kind, volume_id_value, created_at, updated_at) VALUES (?, 'bad-vol', 'filesystem', 'uuid', '123', ?, ?)`},
		{"boot_volume_group set", `INSERT INTO storage_resources (storage_id, slug, resource_kind, boot_volume_group, created_at, updated_at) VALUES (?, 'bad-bvg', 'filesystem', '{}', ?, ?)`},
	}
	for _, tc := range badRows {
		if _, err := store.db.ExecContext(ctx, tc.sql, badID[:], now, now); err == nil {
			t.Errorf("CHECK constraint failed to reject remote filesystem with %s", tc.name)
		}
	}

	// Re-applying 00002_remote_filesystems.sql directly on the populated v2 DB
	// must be idempotent and preserve every row including remote_filesystem_bindings.
	migrationSQL, err := os.ReadFile(filepath.Join("migrations", "00002_remote_filesystems.sql"))
	if err != nil {
		t.Fatal(err)
	}
	cleaned := strings.ReplaceAll(string(migrationSQL), "-- +goose NO TRANSACTION", "")
	cleaned = strings.ReplaceAll(cleaned, "-- +goose Up", "")
	cleaned = strings.ReplaceAll(cleaned, "-- +goose StatementBegin", "")
	cleaned = strings.ReplaceAll(cleaned, "-- +goose StatementEnd", "")
	if _, err := store.db.ExecContext(ctx, cleaned); err != nil {
		t.Fatalf("re-applying 00002_remote_filesystems.sql failed: %v", err)
	}
	assertIntegrityClean(t, store.db)

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen after idempotent re-apply: %v", err)
	}
	defer reopened.Close()

	gotHDFS, err := reopened.GetFilesystemByID(ctx, hdfsID)
	if err != nil || gotHDFS.Remote == nil || gotHDFS.Remote.URI != "hdfs://analytics" {
		t.Fatalf("remote filesystem lost after re-apply + reopen: %+v, err=%v", gotHDFS, err)
	}
}

func assertIntegrityClean(t *testing.T, db *sql.DB) {
	t.Helper()
	var integrity string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatalf("PRAGMA integrity_check: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("PRAGMA integrity_check = %q, want ok", integrity)
	}
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("PRAGMA foreign_key_check reported violations")
	}
}
