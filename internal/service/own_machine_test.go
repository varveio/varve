// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"database/sql"
	"testing"

	"github.com/varveio/varve/internal/extid"
)

// moveToMachine makes the machine named name, added when the
// record has none, the parent of the Filesystem with the ID payload id, as an
// importer records a Filesystem on another machine.
func moveToMachine(t *testing.T, db *sql.DB, id extid.Payload, name string) {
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
	if _, err := db.Exec(`UPDATE storage_resources
SET machine_pk = (SELECT machine_pk FROM machines WHERE name = ?)
WHERE resource_kind = 'filesystem' AND storage_id = ?`, name, id[:]); err != nil {
		t.Fatal(err)
	}
}
