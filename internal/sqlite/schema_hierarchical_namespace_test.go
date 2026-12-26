// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"testing"
)

// TestMigrationElevenKnowsNoNamespace upgrades a version 10 record: its
// inventory of an Azure container says nothing of the account's namespace,
// and the schema then holds a row to one of two answers.
func TestMigrationElevenKnowsNoNamespace(t *testing.T) {
	_, db := versionOneRecord(t)
	migrateTo(t, db, 10)
	execAll(t, db,
		"INSERT INTO storage_resources (storage_pk, storage_id, slug, resource_kind, created_at, updated_at) VALUES (1, randomblob(12), 'media', 'bucket', '2026-12-01T12:00:00Z', '2026-12-01T12:00:00Z')",
		"INSERT INTO bucket_bindings (storage_pk, provider, namespace, bucket_name, settings) VALUES (1, 'azblob', 'mediastore', 'images', '{}')",
		`INSERT INTO inventories (inventory_pk, id, storage_pk, status, ownership, origin, imported_at, location, coverage, object_count, observed_from, observed_through, manifest_sha256)
		 VALUES (1, randomblob(12), 1, 'completed', 'external', 'imported', '2026-12-01T12:00:00Z', 'gs://lists/images/', 'full', 3, '2026-12-01T11:00:00Z', '2026-12-01T12:00:00Z', '`+olderManifest+`')`,
	)
	migrateTo(t, db, 11)

	if got := queryLines(t, db, "SELECT object_count || ' ' || coalesce(hierarchical_namespace, 'unknown') FROM inventories"); !slices.Equal(got, []string{"3 unknown"}) {
		t.Errorf("the upgraded inventory = %q, want it as it was, of an unknown namespace", got)
	}
	if _, err := db.Exec("UPDATE inventories SET hierarchical_namespace = 2"); err == nil {
		t.Error("hierarchical_namespace 2 was taken, want it refused")
	}
	execAll(t, db, "UPDATE inventories SET hierarchical_namespace = 1")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
