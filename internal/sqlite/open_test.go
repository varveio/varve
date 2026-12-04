// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestOpenPolicySchemaAndModes(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "private")
	path := filepath.Join(directory, "varve.db")
	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if runtime.GOOS != "windows" {
		assertMode(t, directory, 0o700)
		assertMode(t, path, 0o600)
	}
	assertPragma(t, store.db, "foreign_keys", "1")
	assertPragma(t, store.db, "journal_mode", "wal")
	assertPragma(t, store.db, "synchronous", "2")
	assertPragma(t, store.db, "busy_timeout", "5000")

	rows, err := store.db.Query("SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	want := []string{"bucket_bindings", "cloud_accounts", "goose_db_version", "inventories", "inventory_handles", "machines", "path_attributes", "path_tags", "paths", "record_machine", "storage_resources"}
	if !reflect.DeepEqual(tables, want) {
		t.Fatalf("tables = %v, want %v", tables, want)
	}
}

func TestOpenReadMissingDoesNotCreateDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "varve.db")
	store, exists, err := OpenRead(context.Background(), path)
	if err != nil || exists || store != nil {
		t.Fatalf("OpenRead = (%v, %v, %v)", store, exists, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read created application directory: %v", err)
	}
}

func TestOpenReadRejectsNewerSchemaWithoutModification(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	seedUnsupportedSchema(t, path)

	read, exists, err := OpenRead(context.Background(), path)
	if err == nil || !exists || read != nil {
		t.Fatalf("OpenRead = (%v, %v, %v), want newer-schema rejection", read, exists, err)
	}

	assertSchemaVersion(t, path, 999)
}

func TestOpenReadRejectsMalformedSchemaVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := store.db.Exec("INSERT INTO goose_db_version(version_id, is_applied) VALUES('malformed', 1)"); err != nil {
		_ = store.Close()
		t.Fatal(err)
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	read, exists, err := OpenRead(context.Background(), path)
	if err == nil || !exists || read != nil {
		t.Fatalf("OpenRead = (%v, %v, %v), want malformed-schema rejection", read, exists, err)
	}
	if !strings.Contains(err.Error(), "read database schema version") {
		t.Fatalf("OpenRead error = %v, want schema-version read error", err)
	}
}

func TestOpenReadCurrentSchemaDoesNotWaitForMigrationLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	lock := flock.New(path + ".migrate.lock")
	if err := lock.Lock(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Unlock() }()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	store, exists, err := OpenRead(ctx, path)
	if err != nil || !exists {
		t.Fatalf("OpenRead = (%v, %v, %v)", store, exists, err)
	}
	defer store.Close()
}

func TestOpenReadAfterMigrationLockReturnsCurrentReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, exists, err := openReadAfterMigrationLock(context.Background(), path)
	if err != nil || !exists {
		t.Fatalf("openReadAfterMigrationLock = (%v, %v, %v)", store, exists, err)
	}
	defer store.Close()

	assertStoreReadOnly(t, store)
}

func TestOpenExistingMigrationDatabaseMissingDoesNotCreateDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	db, err := openExistingMigrationDatabase(context.Background(), path)
	if err == nil || db != nil {
		t.Fatalf("openExistingMigrationDatabase = (%v, %v), want missing-database error", db, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("existing-only migration open created database: %v", err)
	}
}

func TestAttributeTableAndValueCorruptionAreExplicit(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)
	if _, err := store.SetPathAttributes(ctx, id, "runs/", map[string]storage.AttributeValue{"valid": "value"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE path_attributes SET value_json = ? WHERE path = 'runs/'", string([]byte{'"', 0xff, '"'})); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetRegisteredPath(ctx, id.Owner(), "runs/"); err == nil || err.Error() != "database contains invalid attribute string" {
		t.Fatalf("invalid UTF-8 attribute error = %v", err)
	}
	// The schema refuses a value that is not a JSON scalar, so write one
	// past its checks to reach the reader's own guard.
	conn, err := store.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"PRAGMA ignore_check_constraints = ON",
		"UPDATE path_attributes SET value_json = '[]' WHERE path = 'runs/'",
		"PRAGMA ignore_check_constraints = OFF",
	} {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetRegisteredPath(ctx, id.Owner(), "runs/"); err == nil || !strings.Contains(err.Error(), "non-scalar attribute") {
		t.Fatalf("corrupt value read error = %v", err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE path_attributes SET value_json = '9007199254740992' WHERE path = 'runs/'"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetRegisteredPath(ctx, id.Owner(), "runs/"); err == nil || !strings.Contains(err.Error(), "invalid attribute number") {
		t.Fatalf("unsafe stored number read error = %v", err)
	}
	if _, err := store.db.ExecContext(ctx, "DROP TABLE path_attributes"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetRegisteredPath(ctx, id.Owner(), "runs/"); err == nil || !strings.Contains(err.Error(), "path_attributes") {
		t.Fatalf("missing attribute table error = %v", err)
	}
}

func TestOpenRejectsUnsupportedNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varve.db")
	seedUnsupportedSchema(t, path)

	store, err := Open(context.Background(), path)
	if err == nil || store != nil {
		t.Fatalf("Open = (%v, %v), want newer-schema rejection", store, err)
	}

	assertSchemaVersion(t, path, 999)
}

func TestConcurrentFirstOpenAcrossProcesses(t *testing.T) {
	if os.Getenv("VARVE_MIGRATION_HELPER") == "1" {
		store, err := Open(context.Background(), os.Getenv("VARVE_MIGRATION_PATH"))
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		return
	}

	path := filepath.Join(t.TempDir(), "shared", "varve.db")
	commands := []*exec.Cmd{
		exec.Command(os.Args[0], "-test.run=^TestConcurrentFirstOpenAcrossProcesses$"),
		exec.Command(os.Args[0], "-test.run=^TestConcurrentFirstOpenAcrossProcesses$"),
	}
	outputs := make([]bytes.Buffer, len(commands))
	for index, command := range commands {
		command.Env = append(os.Environ(), "VARVE_MIGRATION_HELPER=1", "VARVE_MIGRATION_PATH="+path)
		command.Stdout = &outputs[index]
		command.Stderr = &outputs[index]
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
	}
	for index, command := range commands {
		if err := command.Wait(); err != nil {
			t.Fatalf("migration helper failed: %v\n%s", err, outputs[index].String())
		}
	}

	store, exists, err := OpenRead(context.Background(), path)
	if err != nil || !exists {
		t.Fatalf("OpenRead after concurrent migration = (%v, %v)", exists, err)
	}
	defer store.Close()
	var version int
	if err := store.db.QueryRow("SELECT max(version_id) FROM goose_db_version WHERE is_applied = 1").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != latestSchemaVersion {
		t.Fatalf("migration version = %d", version)
	}
}

func TestRegistrationWritesAreAtomicAndIdempotent(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)

	changed, err := store.RegisterPath(context.Background(), id, "runs/", map[string]string{"purpose": "test"}, now)
	if err != nil || !changed {
		t.Fatalf("first RegisterPath = (%v, %v)", changed, err)
	}
	changed, err = store.RegisterPath(context.Background(), id, "runs/", map[string]string{"purpose": "test"}, now.Add(time.Hour))
	if err != nil || changed {
		t.Fatalf("idempotent RegisterPath = (%v, %v)", changed, err)
	}

	record, err := store.GetRegisteredPath(context.Background(), id.Owner(), "runs/")
	if err != nil {
		t.Fatalf("prefix = (%+v, %v)", record, err)
	}
	if _, err := store.PatchTags(context.Background(), id.Owner(), "runs/", map[string]string{"owner": "me"}, now); err != nil {
		t.Fatal(err)
	}
	record, err = store.GetRegisteredPath(context.Background(), id.Owner(), "runs/")
	if err != nil {
		t.Fatalf("tag patch changed registration: (%+v, %v)", record, err)
	}
}

func TestEveryPathInsertRecordsRegistrationTime(t *testing.T) {
	locator := testtemp.NewDisk(t).Address
	ctx := context.Background()
	store := testStore(t)
	rootTime := time.Date(2026, 8, 26, 8, 0, 0, 0, time.UTC)
	record := storage.FilesystemRecord{
		ID:              extid.Payload{41},
		Slug:            new("registration-times"),
		DeclaredLocator: locator.String(),
		CurrentLocator:  locator.String(),
		CreatedAt:       rootTime,
		UpdatedAt:       rootTime,
	}
	if _, _, err := store.CreateFilesystem(ctx, record, testOwnMachine); err != nil {
		t.Fatal(err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: record.ID}}
	assertStamp := func(path string, want time.Time) {
		t.Helper()

		var got string
		if err := store.db.QueryRowContext(ctx, "SELECT registered_at FROM paths WHERE storage_pk = (SELECT storage_pk FROM storage_resources WHERE storage_id = ?) AND path = ?", id.Payload[:], path).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != formatTime(want) {
			t.Fatalf("%q registered_at stamp = %q, want %q", path, got, formatTime(want))
		}
	}

	description := "atomic"
	operations := []struct {
		path string
		at   time.Time
		run  func(time.Time) error
	}{
		{path: "explicit", at: rootTime.Add(time.Minute), run: func(at time.Time) error {
			_, err := store.RegisterPath(ctx, id, "explicit", nil, at)
			return err
		}},
		{path: "atomic", at: rootTime.Add(2 * time.Minute), run: func(at time.Time) error {
			_, err := store.RegisterPathWithMetadata(ctx, id, "atomic", storage.RegisterPathInput{Description: &description}, at)
			return err
		}},
		{path: "tag", at: rootTime.Add(3 * time.Minute), run: func(at time.Time) error {
			_, err := store.PatchTags(ctx, id.Owner(), "tag", map[string]string{"kind": "test"}, at)
			return err
		}},
		{path: "description", at: rootTime.Add(4 * time.Minute), run: func(at time.Time) error {
			_, err := store.SetDescription(ctx, id.Owner(), "description", "saved", at)
			return err
		}},
		{path: "attribute", at: rootTime.Add(5 * time.Minute), run: func(at time.Time) error {
			_, err := store.SetPathAttributes(ctx, id, "attribute", map[string]storage.AttributeValue{"saved": true}, at)
			return err
		}},
	}

	root, err := store.GetRegisteredPath(ctx, id.Owner(), "")
	if err != nil || !root.RegisteredAt.Equal(rootTime) {
		t.Fatalf("root registered_at = (%v, %v)", root.RegisteredAt, err)
	}
	assertStamp("", rootTime)
	for _, operation := range operations {
		if err := operation.run(operation.at); err != nil {
			t.Fatal(err)
		}
		record, err := store.GetRegisteredPath(ctx, id.Owner(), operation.path)
		if err != nil || !record.RegisteredAt.Equal(operation.at) {
			t.Fatalf("%s registered_at = (%v, %v), want %v", operation.path, record.RegisteredAt, err, operation.at)
		}
		assertStamp(operation.path, operation.at)
	}

	if _, err := store.db.ExecContext(ctx, "DELETE FROM paths WHERE storage_pk = (SELECT storage_pk FROM storage_resources WHERE storage_id = ?) AND path = ?", id.Payload[:], "explicit"); err != nil {
		t.Fatal(err)
	}
	reregisteredAt := rootTime.Add(time.Hour)
	if _, err := store.RegisterPath(ctx, id, "explicit", nil, reregisteredAt); err != nil {
		t.Fatal(err)
	}
	reregistered, err := store.GetRegisteredPath(ctx, id.Owner(), "explicit")
	if err != nil || !reregistered.RegisteredAt.Equal(reregisteredAt) {
		t.Fatalf("re-registration registered_at = (%v, %v), want %v", reregistered.RegisteredAt, err, reregisteredAt)
	}
	assertStamp("explicit", reregisteredAt)
}

func TestRegistrationMetadataFailureRollsBackEveryWrite(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	description := "benchmark output"

	_, err := store.RegisterPathWithMetadata(context.Background(), id, "runs/", storage.RegisterPathInput{
		Tags:        map[string]string{"purpose": "test"},
		Description: &description,
		Attributes:  map[string]storage.AttributeValue{"invalid": struct{}{}},
	}, time.Now().UTC())
	if err == nil {
		t.Fatal("invalid attribute value was accepted")
	}
	if _, err := store.GetRegisteredPath(context.Background(), id.Owner(), "runs/"); !errors.Is(err, storage.ErrPathRecordNotFound) {
		t.Fatalf("failed registration left a Prefix: %v", err)
	}
	tags, err := store.ListTagsForPaths(context.Background(), id.Owner(), []string{"runs/"})
	if err != nil || len(tags) != 0 {
		t.Fatalf("failed registration left tags: (%+v, %v)", tags, err)
	}
}

func TestDeleteTagRetainsRegistrationRows(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Now().UTC()

	if _, err := store.PatchTags(context.Background(), id.Owner(), "metadata/", map[string]string{"a": "b"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteTag(context.Background(), id.Owner(), "metadata/", "a", now); err != nil {
		t.Fatal(err)
	}
	if record, err := store.GetRegisteredPath(context.Background(), id.Owner(), "metadata/"); err != nil {
		t.Fatalf("metadata registration was lost: (%+v, %v)", record, err)
	}

	if _, err := store.RegisterPath(context.Background(), id, "kept/", map[string]string{"a": "b"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteTag(context.Background(), id.Owner(), "kept/", "a", now); err != nil {
		t.Fatal(err)
	}
	if record, err := store.GetRegisteredPath(context.Background(), id.Owner(), "kept/"); err != nil {
		t.Fatalf("registration was pruned: (%+v, %v)", record, err)
	}

	if _, err := store.PatchTags(context.Background(), id.Owner(), "", map[string]string{"a": "b"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteTag(context.Background(), id.Owner(), "", "a", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetRegisteredPath(context.Background(), id.Owner(), ""); err != nil {
		t.Fatalf("empty prefix was pruned: %v", err)
	}
}

func TestGetRegisteredPathRejectsInvalidObservationDecode(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	var storagePK int64
	if err := store.db.QueryRow("SELECT storage_pk FROM storage_resources WHERE storage_id = ?", id.Payload[:]).Scan(&storagePK); err != nil {
		t.Fatal(err)
	}
	_, err := store.db.Exec(`UPDATE paths
SET
  kind = 'directory',
  coverage = 'full',
  observation_source = 'live',
  subtree_file_count = 1,
  subtree_size_bytes = 1,
  subtree_allocated_bytes = 1,
  observed_at = 'not-a-time',
  permission_denied_count = 0,
  nested_mount_count = 0,
  symlink_count = 0,
  over_budget_count = 0,
  io_error_count = 0
WHERE storage_pk = ?
  AND path = ''`, storagePK)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetRegisteredPath(context.Background(), id.Owner(), ""); err == nil || err.Error() != "database contains incomplete prefix observation" {
		t.Fatalf("corrupt observation error = %v", err)
	}
}

func TestPathObservationRepositoryDoesNotInferEvidenceFromPath(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	observedAt := time.Date(2026, 8, 16, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		path        string
		observation storage.ObservationRecord
	}{
		{path: "exact", observation: storage.ObservationRecord{Source: storage.ObservationSourceLive, Kind: reconcile.KindFile, Coverage: reconcile.CoverageFull, Exact: fileFacts(7), ObservedAt: observedAt}},
		{path: "grouped", observation: storage.ObservationRecord{Source: storage.ObservationSourceLive, Kind: reconcile.KindDirectory, Coverage: reconcile.CoverageFull, Stats: filesystemStats(2, 9, nil), ObservedAt: observedAt}},
		{path: "absent", observation: storage.ObservationRecord{Source: storage.ObservationSourceLive, Kind: reconcile.KindAbsent, Coverage: reconcile.CoverageFull, ObservedAt: observedAt}},
	}
	for _, test := range cases {
		if _, err := store.RegisterPath(context.Background(), id, test.path, nil, observedAt); err != nil {
			t.Fatal(err)
		}
		publishObservation(t, store, id, test.path, test.observation)
		stored, err := store.GetRegisteredPath(context.Background(), id.Owner(), test.path)
		if err != nil || stored.Observation == nil {
			t.Fatalf("read %q = (%#v, %v)", test.path, stored, err)
		}
	}
}

func TestPathObservationRepositoryRejectsFileWithoutExactFacts(t *testing.T) {
	observedAt := time.Date(2026, 8, 16, 12, 0, 0, 0, time.UTC)
	observation := storage.ObservationRecord{Source: storage.ObservationSourceLive, Kind: reconcile.KindFile, Coverage: reconcile.CoverageFull, ObservedAt: observedAt}
	if err := validatePathObservation(extid.Filesystem, observation); err == nil {
		t.Fatal("file observation without exact facts unexpectedly validated")
	}

	store := testStore(t)
	id := testFilesystem(t, store)
	if _, err := store.RegisterPath(context.Background(), id, "invalid", nil, observedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishPathRefresh(context.Background(), id, observationRead(id, "invalid", observation)); err == nil {
		t.Fatal("database accepted file observation without exact facts")
	}
}

func TestPathObservationRepositoryRejectsObjectKindForFilesystem(t *testing.T) {
	observedAt := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	store := testStore(t)
	id := testFilesystem(t, store)
	path := "invalid-kind"
	if _, err := store.RegisterPath(context.Background(), id, path, nil, observedAt); err != nil {
		t.Fatal(err)
	}

	assertRepositoryRejectsCrossResourceObservation(t, store, id, path, reconcile.KindObject, observedAt)
}

func TestPathObservationRepositoryRejectsFileKindForBucket(t *testing.T) {
	observedAt := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	store := testStore(t)
	record := storage.BucketRecord{
		ID:           extid.Payload{2},
		Slug:         "archive",
		Provider:     storage.BucketProviderS3,
		Namespace:    "aws",
		Name:         "archive",
		Region:       stringPointer("region-1"),
		UsePathStyle: boolPointer(false),
		CreatedAt:    observedAt,
		UpdatedAt:    observedAt,
	}
	addTestBucket(t, store, record)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}

	assertRepositoryRejectsCrossResourceObservation(t, store, id, "", reconcile.KindFile, observedAt)
}

func assertRepositoryRejectsCrossResourceObservation(t *testing.T, store *Store, id extid.StorageID, path string, invalidKind reconcile.Kind, observedAt time.Time) {
	t.Helper()

	// Object facts carry no allocated bytes, so SQLite alone would accept them
	// and only the Go kind guard rejects an object on a Filesystem.
	exact := fileFacts(1)
	if invalidKind == reconcile.KindObject {
		exact.AllocatedBytes = nil
	}
	observation := storage.ObservationRecord{
		Source:     storage.ObservationSourceLive,
		Kind:       invalidKind,
		Coverage:   reconcile.CoverageFull,
		Exact:      exact,
		ObservedAt: observedAt,
	}
	claim, err := store.ClaimFirstObservation(context.Background(), id, path, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishFirstObservation(context.Background(), id, path, claim, observation, observedAt); err == nil {
		t.Fatal("publish accepted observation kind from the other resource type")
	}

	result, err := store.db.Exec(`UPDATE paths
SET kind = ?,
    coverage = 'full',
    observation_source = 'live',
    entry_size_bytes = 1,
    entry_allocated_bytes = CASE WHEN ? = 'file' THEN 1 END,
    observed_at = ?,
    permission_denied_count = 0,
    nested_mount_count = 0,
    symlink_count = 0,
    over_budget_count = 0,
    io_error_count = 0
WHERE storage_pk = (
  SELECT storage_pk
  FROM storage_resources
  WHERE resource_kind = ? AND storage_id = ?
) AND path = ?`, invalidKind, invalidKind, formatTime(observedAt), resourceKind(id), id.Payload[:], path)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		t.Fatalf("direct invalid observation update = (%d, %v)", changed, err)
	}
	if _, err := store.GetRegisteredPath(context.Background(), id.Owner(), path); err == nil {
		t.Fatal("read accepted observation kind from the other resource type")
	}
}

func TestQueryPathsDecodesCompleteObservationGroup(t *testing.T) {
	store := testStore(t)
	disk := testtemp.NewDisk(t)
	id := testFilesystemAt(t, store, disk)
	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)

	binding, err := store.InventoryListingBinding(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	locator, ok := binding.FilesystemLocator()
	if !ok || locator != disk.Address.String() || binding.Kind() != storage.RefreshBindingFilesystem {
		t.Fatalf("Filesystem refresh binding = (%d, %q, %v)", binding.Kind(), locator, ok)
	}
	publishObservation(t, store, id, "", directoryObservation(now))
	if _, err := store.RegisterPath(context.Background(), id, "unobserved", nil, now); err != nil {
		t.Fatal(err)
	}

	queried, err := store.QueryPaths(context.Background(), storage.PathQuery{Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}}, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	records := queried.Records
	byPath := map[string]storage.PathRecord{}
	for _, record := range records {
		byPath[record.Path] = record
	}
	if observation := byPath[""].Observation; observation == nil || observation.Kind != reconcile.KindDirectory || observation.Stats == nil || observation.Stats.Count != 2 || observation.Stats.Bytes != 8 || !observation.ObservedAt.Equal(now) || observation.BudgetCount != 0 {
		t.Fatalf("queried observation = %#v", observation)
	}
	if observation := byPath["unobserved"].Observation; observation != nil {
		t.Fatalf("unobserved query item has observation = %#v", observation)
	}
}

func TestPublishPathRefreshRecordsAnUnwritableTimeAsUnknown(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)

	observation := directoryObservation(now)
	modified := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	observation.Stats.ModifiedAt = &modified
	publishObservation(t, store, id, "", observation)

	record, err := store.GetRegisteredPath(context.Background(), id.Owner(), "")
	if err != nil || record.Observation == nil || record.Observation.Stats == nil || record.Observation.Stats.ModifiedAt != nil {
		t.Fatalf("observation of a time in year 10000 = (%#v, %v), want an unknown time", record.Observation, err)
	}
}

// directoryObservation is a full live observation of a directory holding
// two files of eight bytes.
func directoryObservation(observedAt time.Time) storage.ObservationRecord {
	return storage.ObservationRecord{
		Source:     storage.ObservationSourceLive,
		Kind:       reconcile.KindDirectory,
		Coverage:   reconcile.CoverageFull,
		Stats:      filesystemStats(2, 8, nil),
		ObservedAt: observedAt,
	}
}

func TestListTagsForPathsUsesExactLiteralPaths(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	tags := map[string]string{
		"":                     "included",
		"literal%/keep/":       "included",
		"literal_/":            "excluded sibling",
		"literal%/":            "included ancestor",
		"literal%/kept/":       "excluded sibling",
		"literal%/keep/child/": "excluded descendant",
		"literal%/keep":        "included exact",
		"under_/target":        "included underscore exact",
		"underx/target":        "excluded underscore sibling",
	}
	for path, value := range tags {
		if _, err := store.PatchTags(context.Background(), id.Owner(), path, map[string]string{"path": value}, now); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := store.ListTagsForPaths(context.Background(), id.Owner(), []string{"literal%/keep", "literal%/", "", "under_/target"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range rows {
		got[row.Path] = row.Value
	}
	want := map[string]string{
		"":              "included",
		"literal%/":     "included ancestor",
		"literal%/keep": "included exact",
		"under_/target": "included underscore exact",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("selected tags = %v, want %v", got, want)
	}
}

func TestGetMetadataStateReadsOptionalRegistrationAndAncestorTags(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	if _, err := store.PatchTags(context.Background(), id.Owner(), "", map[string]string{"lifecycle": "active"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDescription(context.Background(), id.Owner(), "runs/", "Benchmark outputs", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(context.Background(), id.Owner(), "runs/", map[string]string{"owner": "platform"}, now); err != nil {
		t.Fatal(err)
	}

	state, err := store.GetMetadataState(context.Background(), id.Owner(), "runs/")
	if err != nil || state.Registration == nil || state.Registration.Description == nil || *state.Registration.Description != "Benchmark outputs" || len(state.Tags) != 2 {
		t.Fatalf("existing metadata state = (%+v, %v)", state, err)
	}
	absent, err := store.GetMetadataState(context.Background(), id.Owner(), "missing/")
	if err != nil || absent.Registration != nil || len(absent.Tags) != 1 || absent.Tags[0].Path != "" || absent.Tags[0].Value != "active" {
		t.Fatalf("absent metadata state = (%+v, %v)", absent, err)
	}

	missingID := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{255}}}
	if _, err := store.GetMetadataState(context.Background(), missingID.Owner(), "missing/"); !errors.Is(err, storage.ErrStorageNotFound) {
		t.Fatalf("missing storage error = %v", err)
	}
}

func TestQueryPathsPageTagsDeduplicateSharedAncestors(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	if _, err := store.PatchTags(context.Background(), id.Owner(), "", map[string]string{"team": "core"}, now); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"a/", "a/b/", "a/c/"} {
		if _, err := store.RegisterPath(context.Background(), id, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}

	queried, err := store.QueryPaths(context.Background(), storage.PathQuery{
		Filter:      storage.PathFilter{StorageIDs: []extid.StorageID{id}},
		Limit:       100,
		IncludeTags: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	tags := queried.Tags[id.String()]
	if len(tags) != 1 || tags[0] != (storage.TagRecord{Path: "", Key: "team", Value: "core"}) {
		t.Fatalf("page tags = %+v", tags)
	}
}

func TestQueryPathsMatchNoStorageAvoidsDatabase(t *testing.T) {
	store := testStore(t)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	queried, err := store.QueryPaths(context.Background(), storage.PathQuery{
		Filter: storage.PathFilter{MatchNoStorage: true},
		Limit:  100,
	})
	if err != nil || queried.Total != 0 || len(queried.Records) != 0 || queried.HasMore {
		t.Fatalf("empty-storage query = (%+v, %v)", queried, err)
	}
}

func TestQueryPathsDirectoryPathRangeUsesCanonicalContainment(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	for _, path := range []string{"runs/42", "runs/42/x", "runs/42-old", "runs/420"} {
		if _, err := store.RegisterPath(context.Background(), id, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}

	path := "runs/42"
	queried, err := store.QueryPaths(context.Background(), storage.PathQuery{
		Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}, Path: &path},
		Limit:  100,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(queried.Records))
	for index, record := range queried.Records {
		got[index] = record.Path
	}
	want := []string{"runs/42", "runs/42/x"}
	if !reflect.DeepEqual(got, want) || queried.Total != int64(len(want)) {
		t.Fatalf("directory range = %q total %d, want %q", got, queried.Total, want)
	}

	exact := "runs/42/x"
	queried, err = store.QueryPaths(context.Background(), storage.PathQuery{
		Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}, Path: &exact},
		Limit:  100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if queried.Total != 1 || len(queried.Records) != 1 || queried.Records[0].Path != exact {
		t.Fatalf("exact path query = %+v", queried)
	}
}

func TestTagKeyChunksSplitAtSQLiteParameterBoundaryAndDeduplicateValues(t *testing.T) {
	requested := make(map[string][]string, tagKeyQueryChunkSize+1)
	for index := 0; index <= tagKeyQueryChunkSize; index++ {
		requested[fmt.Sprintf("key-%04d", index)] = []string{"accepted", "accepted"}
	}
	filter := newEffectiveTagFilter(requested)
	chunks := tagKeyChunks(filter)
	if len(chunks) != 2 || len(chunks[0]) != tagKeyQueryChunkSize || len(chunks[1]) != 1 {
		t.Fatalf("tag key chunks = %#v", chunks)
	}
	for _, key := range filter {
		if len(key.Accepted) != 1 {
			t.Fatalf("accepted values for %q = %#v", key.Key, key.Accepted)
		}
	}
}

func TestPageTagPairChunksSplitAtSQLiteParameterBoundary(t *testing.T) {
	pairs := make([]pageTagPair, tagPairQueryChunkSize+1)
	chunks := pageTagPairChunks(pairs)
	if len(chunks) != 2 || len(chunks[0]) != tagPairQueryChunkSize || len(chunks[1]) != 1 {
		t.Fatalf("pair chunks = %#v", chunks)
	}
}

func TestDrainFilteredCandidatePathsClosesCursorBeforeReturn(t *testing.T) {
	rows := &fakeCandidatePathRows{paths: []string{"a/", "b/"}}
	request := storage.PathQuery{Tags: map[string][]string{"team": {"core"}}, Limit: 1}
	scan := filteredPathScan{Request: request, Filter: newEffectiveTagFilter(request.Tags)}
	resource := selectedStorage{StoragePK: 7}
	direct := directTagIndex{"": {"team": "core"}}

	if err := drainFilteredCandidatePaths(rows, &scan, resource, direct); err != nil {
		t.Fatal(err)
	}
	if !rows.closed {
		t.Fatal("candidate path cursor was not closed before the helper returned")
	}
	if scan.Selection.Total != 2 || len(scan.Selection.Pairs) != 1 || !scan.Selection.HasMore {
		t.Fatalf("candidate scan = %+v", scan.Selection)
	}
}

type fakeCandidatePathRows struct {
	paths  []string
	index  int
	closed bool
}

func (rows *fakeCandidatePathRows) Next() bool {
	return rows.index < len(rows.paths)
}

func (rows *fakeCandidatePathRows) Scan(destinations ...any) error {
	path := destinations[0].(*string)
	*path = rows.paths[rows.index]
	rows.index++
	return nil
}

func (rows *fakeCandidatePathRows) Err() error {
	return nil
}

func (rows *fakeCandidatePathRows) Close() error {
	rows.closed = true
	return nil
}

func TestWriterContentionReturnsUnavailable(t *testing.T) {
	locator := testtemp.NewDisk(t).Address
	path := filepath.Join(t.TempDir(), "varve.db")
	first, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	tx, err := first.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO storage_resources (
  storage_id,
  slug,
  resource_kind,
  created_at,
  updated_at
) VALUES (
  ?,
  'held',
  'bucket',
  '2026-08-13T00:00:00.000000000Z',
  '2026-08-13T00:00:00.000000000Z'
)`, make([]byte, 12)); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	_, _, err = second.CreateFilesystem(ctx, storage.FilesystemRecord{ID: extid.Payload{1}, Slug: new("other"), DeclaredLocator: locator.String(), CurrentLocator: locator.String(), CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}, testOwnMachine)
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeUnavailable {
		t.Fatalf("contended writer error = %v", err)
	}
}

func testStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func testFilesystem(t *testing.T, store *Store) extid.StorageID {
	t.Helper()
	return testFilesystemAt(t, store, testtemp.NewDisk(t))
}

func testFilesystemAt(t *testing.T, store *Store, disk testtemp.Disk) extid.StorageID {
	t.Helper()

	locator := disk.Address.String()
	record := storage.FilesystemRecord{ID: extid.Payload{1}, Slug: new("work"), DeclaredLocator: locator, CurrentLocator: locator, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if _, _, err := store.CreateFilesystem(context.Background(), record, testOwnMachine); err != nil {
		t.Fatal(err)
	}
	return extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: record.ID}}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %o, want %o", path, got, want)
	}
}

func assertStoreReadOnly(t *testing.T, store *Store) {
	t.Helper()

	if _, err := store.db.ExecContext(context.Background(), "DELETE FROM path_tags WHERE 1 = 0"); err == nil {
		t.Fatal("read Store accepted a write statement")
	}
}

func assertPragma(t *testing.T, db *sql.DB, name, want string) {
	t.Helper()
	var got string
	if err := db.QueryRow("PRAGMA " + name).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("PRAGMA %s = %q, want %q", name, got, want)
	}
}

// TestOpenRejectsVersion28 covers a record left at an earlier schema
// version: it is refused and left as it is, since no upgrade path exists.
func TestOpenRejectsVersion28(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "varve.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("UPDATE goose_db_version SET version_id = ? WHERE version_id = ?", 28, latestSchemaVersion); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	const refusal = "newer than supported"
	if store, err := Open(ctx, path); err == nil || store != nil || !strings.Contains(err.Error(), refusal) {
		t.Fatalf("Open = (%v, %v), want version-28 rejection", store, err)
	}
	if read, exists, err := OpenRead(ctx, path); err == nil || !exists || read != nil || !strings.Contains(err.Error(), refusal) {
		t.Fatalf("OpenRead = (%v, %v, %v), want version-28 rejection", read, exists, err)
	}

	assertSchemaVersion(t, path, 28)
}

func seedUnsupportedSchema(t *testing.T, path string) {
	t.Helper()

	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("INSERT INTO goose_db_version(version_id, is_applied) VALUES(999, 1)"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func assertSchemaVersion(t *testing.T, path string, want int) {
	t.Helper()

	raw, err := sql.Open("sqlite", readDataSourceName(path))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()

	var version int
	if err := raw.QueryRow("SELECT max(version_id) FROM goose_db_version WHERE is_applied = 1").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != want {
		t.Fatalf("schema version = %d, want %d", version, want)
	}
}
