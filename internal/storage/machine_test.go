// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	_ "modernc.org/sqlite"
)

// machineFixture is one record holding a local Filesystem and a Filesystem
// on another machine at the same locator, as an import produces.
type machineFixture struct {
	service   *storage.Service
	refresher *storage.Refresher
	local     extid.StorageID
	remote    extid.StorageID
	database  string
	locator   string
}

func newMachineFixture(t *testing.T) machineFixture {
	t.Helper()
	ctx := context.Background()
	database := filepath.Join(t.TempDir(), "varve.db")
	store := openTestStore(ctx, t, database)

	now := func() time.Time { return time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC) }
	machine := mountedMachine(everyFolderIsATop)
	machine.Files = localfs.Inspector{}
	machine.Children = localfs.NewSource("test")
	machine.Hostname = func() (string, error) { return testOwnMachine.Name, nil }
	service := teststorage.New(store, machine, storage.Readers{}, now, rand.Reader)
	refresher := storage.NewRefresher(store, filesystemResolver{source: localfs.NewSource("test")}, service, now)

	directory := t.TempDir()
	created, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory, MountOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	local := created.Resource.ID()

	locator := created.Resource.Filesystem.CurrentLocator
	remote := insertOtherMachineFilesystem(t, database, "laptop-work", "laptop", locator)

	return machineFixture{
		service:   service,
		refresher: refresher,
		local:     local,
		remote:    remote,
		database:  database,
		locator:   locator,
	}
}

// insertOtherMachineFilesystem writes the rows an importer writes for a
// Filesystem whose locator is valid on machine.
func insertOtherMachineFilesystem(t *testing.T, database, slug, machine, locator string) extid.StorageID {
	t.Helper()
	value, err := extid.NewPayload(time.Now(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stamp := "2026-11-03T12:00:00.000000000Z"
	machinePK := ensureMachine(t, db, machine)
	result, err := db.Exec(`INSERT INTO storage_resources (
  storage_id,
  slug,
  resource_kind,
  declared_locator,
  current_locator,
  machine_pk,
  created_at,
  updated_at
) VALUES (?, ?, 'filesystem', ?, ?, ?, ?, ?)`, value[:], slug, locator, locator, machinePK, stamp, stamp)
	if err != nil {
		t.Fatal(err)
	}
	storagePK, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO paths (storage_pk, path, registered_at, updated_at) VALUES (?, '', ?, ?)`, storagePK, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	return extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: value}}
}

func TestOtherMachineLocatorIsUniquePerMachine(t *testing.T) {
	fixture := newMachineFixture(t)
	locator := fixture.locator

	db, err := sql.Open("sqlite", fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// The fixture already holds one Filesystem at locator on each of two
	// machines; a second on either machine is refused.
	for _, machine := range []string{"laptop", testOwnMachine.Name} {
		machinePK := ensureMachine(t, db, machine)
		_, err := db.Exec(`INSERT INTO storage_resources (
  storage_id,
  resource_kind,
  declared_locator,
  current_locator,
  machine_pk,
  created_at,
  updated_at
) VALUES (randomblob(12), 'filesystem', ?, ?, ?, '2026-11-03T12:00:00.000000000Z', '2026-11-03T12:00:00.000000000Z')`, locator, locator, machinePK)
		if err == nil {
			t.Fatalf("second Filesystem at %s on machine %s was accepted", locator, machine)
		}
	}
}

// machineService is a service on a fresh record whose host is named host.
func machineService(t *testing.T, host string) *storage.Service {
	t.Helper()
	service := testServiceWith(t, storage.Machine{Hostname: func() (string, error) { return host, nil }}, storage.Readers{})
	return service
}
