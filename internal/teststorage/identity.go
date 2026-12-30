// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package teststorage

import (
	"database/sql"
	"testing"
)

// identityTrigger refuses a change of what a storage is.
const identityTrigger = "storages_identity_fixed"

// ChangeIdentity runs statements that change a storage in place into one that
// only another binary records, such as a Bucket of a provider this one does
// not know. The record refuses such a change of itself, so the trigger that
// refuses it is dropped for the statements and made again as it was.
func ChangeIdentity(t testing.TB, db *sql.DB, statements ...string) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	var trigger string
	if err := tx.QueryRow("SELECT sql FROM sqlite_schema WHERE type = 'trigger' AND name = ?", identityTrigger).Scan(&trigger); err != nil {
		t.Fatal(err)
	}
	all := append([]string{"DROP TRIGGER " + identityTrigger}, statements...)
	for _, statement := range append(all, trigger) {
		if _, err := tx.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
