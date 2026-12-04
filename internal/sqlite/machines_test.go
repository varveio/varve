// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestSchemaRefusesAParentThatIsNotAMachine(t *testing.T) {
	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()

	ctx := context.Background()
	store := testStore(t)
	testFilesystem(t, store)
	for _, parent := range []any{nil, int64(999)} {
		_, err := store.db.ExecContext(ctx, `INSERT INTO storage_resources (
  storage_id,
  resource_kind,
  declared_locator,
  current_locator,
  machine_pk,
  created_at,
  updated_at
) VALUES (
  randomblob(12),
  'filesystem',
  ?,
  ?,
  ?,
  '2026-11-23T12:00:00.000000000Z',
  '2026-11-23T12:00:00.000000000Z'
)`, locator, locator, parent)
		if err == nil {
			t.Fatalf("filesystem with missing parent %v was accepted", parent)
		}
	}

	_, err := store.db.ExecContext(ctx, `INSERT INTO storage_resources (
  storage_id,
  slug,
  resource_kind,
  machine_pk,
  created_at,
  updated_at
) VALUES (
  randomblob(12),
  'lake',
  'bucket',
  (SELECT machine_pk FROM record_machine),
  '2026-11-23T12:00:00.000000000Z',
  '2026-11-23T12:00:00.000000000Z'
)`)
	if err == nil {
		t.Fatal("a Bucket with a parent machine was accepted")
	}
}

// TestRenamingTheMachineLeavesOtherTags renames the record's own machine
// and leaves every tag but varve.machine_slug as it was, the
// varve.storage.machine copies an earlier version wrote on Varve's own
// folders included.
func TestRenamingTheMachineLeavesOtherTags(t *testing.T) {
	locator := testtemp.NewDisk(t).Address
	ctx := context.Background()
	store := testStore(t)
	home := testFilesystem(t, store)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	other := storage.FilesystemRecord{ID: extid.Payload{2}, DeclaredLocator: locator.String(), CurrentLocator: locator.String(), CreatedAt: now, UpdatedAt: now}
	if _, _, err := store.CreateFilesystem(ctx, other, testOwnMachine); err != nil {
		t.Fatal(err)
	}
	unrelated := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: other.ID}}
	folder := "inventories/" + home.String()

	write := func(id extid.StorageID, path, key, value string) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, `INSERT OR IGNORE INTO paths (storage_pk, path, registered_at, updated_at)
VALUES ((SELECT storage_pk FROM storage_resources WHERE storage_id = ?), ?, ?, ?)`, id.Payload[:], path, formatTime(now), formatTime(now)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.ExecContext(ctx, `INSERT INTO path_tags (storage_pk, path, key, value)
VALUES ((SELECT storage_pk FROM storage_resources WHERE storage_id = ?), ?, ?, ?)`, id.Payload[:], path, key, value); err != nil {
			t.Fatal(err)
		}
	}
	write(home, "inventories", "varve.contents", "inventories")
	write(home, folder, "varve.storage.machine", testOwnMachine.Name)
	write(home, "elsewhere", "varve.storage.machine", testOwnMachine.Name)
	write(unrelated, folder, "varve.storage.machine", testOwnMachine.Name)
	deeper := "home/u/.varveio/inventories"
	write(unrelated, deeper, "varve.contents", "inventories")
	write(unrelated, deeper+"/"+home.String(), "varve.storage.machine", testOwnMachine.Name)

	slug := "desk"
	renamed, err := store.UpdateRecordMachine(ctx, storage.OwnMachine{ID: extid.Payload{0xaa}, Name: "other"}, storage.MachineUpdate{Slug: &slug}, now)
	if err != nil || renamed.Name != "desk" || renamed.ID != testOwnMachine.ID {
		t.Fatalf("UpdateRecordMachine() = (%+v, %v), want the own machine renamed", renamed, err)
	}
	for _, test := range []struct {
		id   extid.StorageID
		path string
		want string
	}{
		{home, folder, testOwnMachine.Name},
		{home, "elsewhere", testOwnMachine.Name},
		{unrelated, folder, testOwnMachine.Name},
		{unrelated, deeper + "/" + home.String(), testOwnMachine.Name},
	} {
		tags, err := store.ListTagsForPaths(ctx, test.id.Owner(), []string{test.path})
		if err != nil || len(tags) != 1 || tags[0].Value != test.want {
			t.Fatalf("%s %s after the rename = (%+v, %v), want %q", test.id, test.path, tags, err, test.want)
		}
	}
}

func TestStorageOnlyWritesRefuseAMachineRow(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	if _, err := store.UpdateRecordMachine(ctx, testOwnMachine, storage.MachineUpdate{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	wrapped := extid.StorageID{ID: extid.NewMachineID(testOwnMachine.ID).ID}

	if _, err := store.SetPathAttributes(ctx, wrapped, "home", map[string]storage.AttributeValue{"ready": true}, time.Now()); err == nil {
		t.Fatal("an attribute write reached the machine")
	}
	var rows int
	if err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM paths`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("paths under the machine = (%d, %v), want none", rows, err)
	}
}

func TestMachineReadsItsOwnMetadata(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	start := time.Now().UTC()
	record, err := store.UpdateRecordMachine(ctx, testOwnMachine, storage.MachineUpdate{}, start)
	if err != nil {
		t.Fatal(err)
	}
	owner := extid.NewMachineID(record.ID).Owner()
	if _, err := store.SetDescription(ctx, owner, "", "Test machine", start); err != nil {
		t.Fatal(err)
	}
	state, err := store.GetMetadataState(ctx, owner, "")
	if err != nil || state.Registration == nil || state.Registration.Attributes == nil {
		t.Fatalf("machine metadata = (%+v, %v), want an empty attributes object", state.Registration, err)
	}
	taggedAt := start.Add(time.Hour)
	tags := map[string]string{"owner": "team"}
	if _, err := store.PatchTags(ctx, owner, "", tags, taggedAt); err != nil {
		t.Fatal(err)
	}
	if res, err := store.PatchTags(ctx, owner, "", tags, taggedAt.Add(time.Hour)); err != nil || res.MetadataChanged {
		t.Fatalf("repeated tag write = (%+v, %v)", res, err)
	}

	got, err := store.GetMachineByID(ctx, record.ID)
	if err != nil || got.Description == nil || *got.Description != "Test machine" || got.Tags["owner"] != "team" || !got.UpdatedAt.Equal(taggedAt) {
		t.Fatalf("machine metadata = (%+v, %v)", got, err)
	}
	if changed, err := store.DeleteTag(ctx, owner, "", "owner", taggedAt.Add(time.Hour)); err != nil || !changed {
		t.Fatalf("delete tag = (%t, %v)", changed, err)
	}
	if changed, err := store.ClearDescription(ctx, owner, "", taggedAt.Add(time.Hour)); err != nil || !changed {
		t.Fatalf("clear description = (%t, %v)", changed, err)
	}
	got, err = store.GetMachineByID(ctx, record.ID)
	if err != nil || got.Description != nil || len(got.Tags) != 0 {
		t.Fatalf("cleared machine metadata = (%+v, %v)", got, err)
	}
}
