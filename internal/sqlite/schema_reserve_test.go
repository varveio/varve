// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import "testing"

// TestFreshSchemaInventoryRetention checks the retention values a fresh
// record accepts and its default. Inventory lineage lives in the manifest.
func TestFreshSchemaInventoryRetention(t *testing.T) {
	store := testStore(t)
	testFilesystem(t, store)
	db := store.db

	var retention string
	if err := db.QueryRow(`SELECT inventory_retention FROM storage_resources`).Scan(&retention); err != nil {
		t.Fatal(err)
	}
	if retention != "two" {
		t.Fatalf("inventory_retention = %q, want two", retention)
	}
	for _, value := range []string{"latest", "two", "all"} {
		if _, err := db.Exec(`UPDATE storage_resources SET inventory_retention = ?`, value); err != nil {
			t.Fatalf("inventory_retention = %q: %v", value, err)
		}
	}
	if _, err := db.Exec(`UPDATE storage_resources SET inventory_retention = 'none'`); err == nil {
		t.Fatal("inventory_retention = none was accepted")
	}

	var parentColumns int
	if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('inventories') WHERE name = 'parent_inventory_id'").Scan(&parentColumns); err != nil {
		t.Fatal(err)
	}
	if parentColumns != 0 {
		t.Fatal("the fresh schema contains parent_inventory_id")
	}
}
