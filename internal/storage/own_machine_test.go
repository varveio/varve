// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"database/sql"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// testOwnMachine is the record's own machine a test's first Filesystem
// creates.
var testOwnMachine = storage.OwnMachine{ID: extid.Payload{0xfe, 0x01}, Name: "test-machine"}

// ensureMachine returns the key of the machine named name, adding
// it as an importer does when the record has none.
func ensureMachine(t *testing.T, db *sql.DB, name string) int64 {
	t.Helper()
	stamp := "2026-11-03T12:00:00.000000000Z"
	if _, err := db.Exec(`INSERT INTO machines (
  machine_id,
  name,
  created_at,
  updated_at
)
SELECT
  randomblob(12),
  ?,
  ?,
  ?
WHERE NOT EXISTS (SELECT 1 FROM machines WHERE name = ?)`, name, stamp, stamp, name); err != nil {
		t.Fatal(err)
	}
	var machinePK int64
	if err := db.QueryRow(`SELECT machine_pk FROM machines WHERE name = ?`, name).Scan(&machinePK); err != nil {
		t.Fatal(err)
	}

	return machinePK
}

// moveToMachine makes the machine named name the parent of the Filesystem
// with the ID payload id, as an importer records a Filesystem on another
// machine.
func moveToMachine(t *testing.T, database string, id extid.Payload, name string) {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	machinePK := ensureMachine(t, db, name)
	if _, err := db.Exec(`UPDATE storage_resources SET machine_pk = ? WHERE resource_kind = 'filesystem' AND storage_id = ?`, machinePK, id[:]); err != nil {
		t.Fatal(err)
	}
}
