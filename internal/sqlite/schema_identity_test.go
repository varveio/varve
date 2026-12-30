// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/sqlite/migrations"
)

// baselineSHA256 is the digest of 00001_schema.sql.
const baselineSHA256 = "db6f9286707c93d420d53c2591b7b9c8b4056fa40107e6ff6b3fd47862e9270b"

// TestBaselineNeverChanges pins the baseline. A record keeps the tables it
// was made with, and an open applies only migrations it has not applied, so
// an edit reaches no record that a release made.
func TestBaselineNeverChanges(t *testing.T) {
	baseline, err := migrations.Files.ReadFile("00001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(baseline)
	if got := hex.EncodeToString(digest[:]); got != baselineSHA256 {
		t.Errorf("00001_schema.sql has the SHA-256 %s, want %s.\n"+
			"After the release of 0.5.0 this file never changes: undo the edit and add a numbered migration.\n"+
			"Before it, put the new digest in baselineSHA256.", got, baselineSHA256)
	}
}

// TestSchemaFingerprintOfAFreshRecord compares what the migrations leave
// with the fingerprint an open requires.
func TestSchemaFingerprintOfAFreshRecord(t *testing.T) {
	db := migratedDatabase(t, migrations.Files)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	got, err := schemaFingerprint(t.Context(), tx)
	if err != nil {
		t.Fatal(err)
	}
	if want := schemaFingerprints[latestSchemaVersion]; got != want {
		t.Errorf("the migrations leave a schema with the fingerprint %s, want %s.\n"+
			"With a new migration, add its version to schemaFingerprints and raise latestSchemaVersion. "+
			"The fingerprint of a released version never changes.", got, want)
	}
	if len(schemaFingerprints) != latestSchemaVersion {
		t.Errorf("schemaFingerprints has %d versions, want %d", len(schemaFingerprints), latestSchemaVersion)
	}
}

// TestEveryCheckHasAName: SQLite drops a CHECK by its name alone, so one
// without a name can change only with its whole table. A name begins with its
// table's and is the only one of its kind.
func TestEveryCheckHasAName(t *testing.T) {
	db := migratedDatabase(t, migrations.Files)
	check := regexp.MustCompile(`(?i)\bCHECK\s*\(`)
	named := regexp.MustCompile(`\bCONSTRAINT (\w+) CHECK \(`)
	comment := regexp.MustCompile(`--.*`)

	for _, line := range queryLines(t, db, "SELECT name || ' ' || sql FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite%' AND name <> 'goose_db_version'") {
		table, statement, _ := strings.Cut(line, " ")
		statement = comment.ReplaceAllString(statement, "")

		names := []string{}
		for _, match := range named.FindAllStringSubmatch(statement, -1) {
			names = append(names, match[1])
			if !strings.HasPrefix(match[1], table+"_") {
				t.Errorf("the constraint %s does not begin with its table %s", match[1], table)
			}
		}
		if all := len(check.FindAllString(statement, -1)); all != len(names) {
			t.Errorf("%s has %d CHECK constraints and %d names", table, all, len(names))
		}
		slices.Sort(names)
		if unique := slices.Compact(slices.Clone(names)); len(unique) != len(names) {
			t.Errorf("%s names two constraints alike: %v", table, names)
		}
	}
}

// TestCheckChangesWithoutARebuild replaces an enumeration as a migration can.
func TestCheckChangesWithoutARebuild(t *testing.T) {
	db := migratedDatabase(t, migrations.Files)
	insert := "INSERT INTO machines (machine_id, name, created_at, updated_at) VALUES (zeroblob(13), 'long', 't', 't')"
	if _, err := db.Exec(insert); err == nil || !isConstraint(err) {
		t.Fatalf("insert = %v, want a constraint error", err)
	}

	execAll(t, db,
		"ALTER TABLE machines DROP CONSTRAINT machines_machine_id",
		"ALTER TABLE machines ADD CONSTRAINT machines_machine_id CHECK (length(machine_id) = 13)",
		insert,
	)
}
