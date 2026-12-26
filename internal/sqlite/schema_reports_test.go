// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"testing"
)

// TestMigrationNineTakesNothingForAReport upgrades a version 8 record: its
// imported inventory and the observation read from it are of a listing, as they
// were. After it, a report states one time and is imported, which the schema
// holds a row to.
func TestMigrationNineTakesNothingForAReport(t *testing.T) {
	path, db := versionOneRecord(t)
	migrateTo(t, db, 8)
	execAll(t, db,
		"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (1, randomblob(12), 'logs', 'bucket', '2026-12-01T12:00:00Z', '2026-12-01T12:00:00Z')",
		"INSERT INTO bucket_bindings (storage_pk, provider, namespace, bucket_name, settings) VALUES (1, 'gcs', 'gcs', 'logs', '{}')",
		`INSERT INTO inventories (inventory_pk, id, storage_pk, status, ownership, origin, imported_at, location, coverage, object_count, observed_from, observed_through, manifest_sha256)
		 VALUES (1, randomblob(12), 1, 'completed', 'external', 'imported', '2026-12-01T12:00:00Z', 'gs://lists/logs/', 'full', 0, '2026-12-01T11:00:00Z', '2026-12-01T12:00:00Z', '`+olderManifest+`')`,
		"INSERT INTO paths (storage_pk, path, updated_at, registered_at) VALUES (1, '', '2026-12-01T12:00:00Z', '2026-12-01T12:00:00Z')",
	)
	migrateTo(t, db, 9)

	if got := queryLines(t, db, "SELECT coalesce(report_format, 'none') || ' ' || observation_from_report FROM inventories JOIN paths USING (storage_pk)"); !slices.Equal(got, []string{"none 0"}) {
		t.Errorf("report_format and observation_from_report = %q, want none 0", got)
	}
	for _, refused := range []string{
		"UPDATE inventories SET report_format = 's3-inventory'", // it began before it ended
		"UPDATE inventories SET report_format = '', observed_from = observed_through",
		"UPDATE paths SET observation_from_report = 1", // it has no observation
	} {
		if _, err := db.Exec(refused); err == nil {
			t.Errorf("%s was taken, want it refused", refused)
		}
	}
	execAll(t, db, "UPDATE inventories SET report_format = 's3-inventory', observed_from = observed_through")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open of the upgraded record = %v", err)
	}
	defer store.Close()
}
