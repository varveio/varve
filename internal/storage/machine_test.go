// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"path/filepath"
	"strings"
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

	stamp := time.Now().UnixMicro()
	machinePK := ensureMachine(t, db, machine)
	result, err := db.Exec(`INSERT INTO storages (
  storage_id,
  slug,
  kind,
  filesystem_uri,
  machine_pk,
  marker_required,
  created_at,
  updated_at
) VALUES (?, ?, 'machine_filesystem', ?, ?, 0, ?, ?)`, value[:], slug, locator, machinePK, stamp, stamp)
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
		_, err := db.Exec(`INSERT INTO storages (
  storage_id,
  kind,
  filesystem_uri,
  machine_pk,
  marker_required,
  created_at,
  updated_at
) VALUES (randomblob(12), 'machine_filesystem', ?, ?, 0, 0, 0)`, locator, machinePK)
		if err == nil || !strings.Contains(err.Error(), "storage already present") {
			t.Fatalf("a second Filesystem at %s on machine %s = %v, want it refused as already present", locator, machine, err)
		}
	}
}

// machineService is a service on a fresh record whose host is named host.
func machineService(t *testing.T, host string) *storage.Service {
	t.Helper()
	service := testServiceWith(t, storage.Machine{Hostname: func() (string, error) { return host, nil }}, storage.Readers{})
	return service
}
