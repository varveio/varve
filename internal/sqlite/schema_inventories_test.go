// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"strings"
	"testing"
)

// The inventories every write of TestTheSchemaRefusesAnImpossibleInventory is
// made beside: two completed ones of storage 1, the first in use, one of
// storage 2, and one of storage 1 in each other status.
var inventoryRows = []string{
	completedInventory(1, 1, "aa"),
	completedInventory(2, 1, "bb"),
	completedInventory(3, 2, "cc"),
	attemptedInventory(4, 1, "'running'", "attempt_started_at", "1"),
	attemptedInventory(5, 1, "'interrupted'", "finished_at, interruption_reason", "2, 'network'"),
	attemptedInventory(6, 1, "'failed'", "finished_at, listing_error", `2, '{"code":"LISTING_FAILED"}'`),
	attemptedInventory(7, 1, "'canceled'", "finished_at, cancel_requested_at", "2, 1"),
	attemptedInventory(8, 2, "'pending'", "stage", "'starting'"),
	"INSERT INTO inventory_selections (storage_pk, inventory_pk, manifest_sha256, put_in_use_at) VALUES (1, 1, X'" + strings.Repeat("aa", 32) + "', 3)",
}

func completedInventory(key, storagePK int, manifest string) string {
	return attemptedInventory(key, storagePK, "'completed'", "finished_at, coverage, file_count, observed_from, observed_at, published_at, manifest_sha256",
		"2, 'full', 4, 1, 2, 2, X'"+strings.Repeat(manifest, 32)+"'")
}

func attemptedInventory(key, storagePK int, status, columns, values string) string {
	number := string(rune('0' + key))
	return "INSERT INTO inventories (inventory_pk, inventory_id, storage_pk, ownership, attempt, auth_mode, created_at, status, " + columns + ") VALUES (" +
		number + ", X'" + strings.Repeat("0", 23) + number + "', " + string(rune('0'+storagePK)) + ", 'managed', 1, 'signed', 0, " + status + ", " + values + ")"
}

// committedInventory is an inventory of a storage that a client committed.
func committedInventory(storagePK int, ownership, status, columns, values string) string {
	return "INSERT INTO inventories (inventory_id, storage_pk, origin, ownership, created_at, status, " + columns + ") VALUES (X'" +
		strings.Repeat("0", 23) + "a', " + string(rune('0'+storagePK)) + ", 'imported', '" + ownership + "', 0, " + status + ", " + values + ")"
}

// TestTheSchemaTakesACommittedInventoryInEveryStatus writes inventories that a
// client commits, received and external, in each status without a result, and
// one that is pending, runs and completes.
func TestTheSchemaTakesACommittedInventoryInEveryStatus(t *testing.T) {
	store := testStore(t)
	execAll(t, store.db, storageRows...)

	for status, set := range map[string][2]string{
		"pending":     {"stage", "NULL"},
		"running":     {"attempt_started_at", "1"},
		"canceling":   {"attempt_started_at, cancel_requested_at", "1, 1"},
		"interrupted": {"finished_at, interruption_reason", "2, 'process_lost'"},
		"failed":      {"finished_at, listing_error", `2, '{"code":"LISTING_FAILED"}'`},
		"canceled":    {"finished_at, cancel_requested_at", "2, 1"},
	} {
		for ownership, location := range map[string]string{"received": "NULL", "external": "'/copy'"} {
			statement := committedInventory(3, ownership, "'"+status+"'", set[0]+", location", set[1]+", "+location)
			if err := acceptedThenUndone(t.Context(), store, statement); err != nil {
				t.Errorf("%s %s inventory: %v", status, ownership, err)
			}
		}
	}

	execAll(t, store.db,
		committedInventory(3, "received", "'pending'", "commit_key", blob32("0a")),
		"UPDATE inventories SET status = 'running', attempt_started_at = 1",
		"UPDATE inventories SET status = 'completed', finished_at = 2, coverage = 'full', file_count = 4, observed_from = 1, observed_at = 2, manifest_sha256 = "+blob32("0a"),
	)
}

// TestTheSchemaRefusesAnImpossibleInventory writes, straight into the
// database, inventories whose columns contradict their status and selections
// of an inventory that cannot be in use, and finds each refused by the rule
// it breaks.
func TestTheSchemaRefusesAnImpossibleInventory(t *testing.T) {
	store := testStore(t)
	execAll(t, store.db, storageRows...)
	execAll(t, store.db, inventoryRows...)

	const (
		first       = " WHERE inventory_pk = 1"
		second      = " WHERE inventory_pk = 2"
		running     = " WHERE inventory_pk = 4"
		interrupted = " WHERE inventory_pk = 5"
		failed      = " WHERE inventory_pk = 6"
		canceled    = " WHERE inventory_pk = 7"
		pending     = " WHERE inventory_pk = 8"
	)
	digest := func(pair string) string { return "X'" + strings.Repeat(pair, 32) + "'" }
	for _, write := range []struct {
		name      string
		statement string
		rule      string
	}{
		{"a completed inventory without a result", "UPDATE inventories SET coverage = NULL, observed_at = NULL, manifest_sha256 = NULL" + second, "inventories_completed_has_result"},
		{"a completed inventory without a manifest", "UPDATE inventories SET manifest_sha256 = NULL" + second, "inventories_completed_has_result"},
		{"a completed inventory without an end of its listing", "UPDATE inventories SET observed_at = NULL" + second, "inventories_completed_has_result"},
		{"a running inventory with a result", "UPDATE inventories SET coverage = 'full', observed_at = 2, manifest_sha256 = " + digest("dd") + running, "inventories_completed_has_result"},
		{"a failed inventory with a manifest", "UPDATE inventories SET manifest_sha256 = " + digest("dd") + failed, "inventories_completed_has_result"},
		{"a running inventory with a count", "UPDATE inventories SET file_count = 1" + running, "inventories_result_when_completed"},
		{"a canceled inventory with a use error", "UPDATE inventories SET use_error = 'INVENTORY_NOT_USABLE'" + canceled, "inventories_result_when_completed"},
		{"details of no use error", "UPDATE inventories SET use_error_details = '{}'" + second, "inventories_use_error_details_need_error"},
		{"an interruption of a completed inventory", "UPDATE inventories SET interruption_reason = 'network'" + second, "inventories_interruption"},
		{"an interruption of a running inventory", "UPDATE inventories SET interruption_reason = 'network'" + running, "inventories_interruption"},
		{"a failed inventory without an error", "UPDATE inventories SET listing_error = NULL" + failed, "inventories_failure"},
		{"an interrupted inventory with an error", `UPDATE inventories SET listing_error = '{"code":"LISTING_FAILED"}'` + interrupted, "inventories_failure"},
		{"a running inventory that has settled", "UPDATE inventories SET finished_at = 2" + running, "inventories_finished"},
		{"a canceled inventory that has not settled", "UPDATE inventories SET finished_at = NULL" + canceled, "inventories_finished"},
		{"a pending inventory whose attempt began", "UPDATE inventories SET attempt_started_at = 1" + pending, "inventories_attempt_started"},
		{"a running inventory whose attempt did not begin", "UPDATE inventories SET attempt_started_at = NULL" + running, "inventories_attempt_started"},
		{"a running inventory asked to stop", "UPDATE inventories SET cancel_requested_at = 1" + running, "inventories_cancel_requested"},
		{"a canceling inventory nobody asked to stop", "UPDATE inventories SET status = 'canceling'" + running, "inventories_cancel_requested"},
		{"a running inventory whose lister is starting", "UPDATE inventories SET stage = 'starting'" + running, "inventories_stage"},
		{"a part of a filesystem's space", "UPDATE inventories SET filesystem_total_bytes = 1" + second, "inventories_filesystem_space"},
		{"a second live inventory", "UPDATE inventories SET status = 'pending', attempt_started_at = NULL, interruption_reason = NULL, finished_at = NULL" + interrupted, "inventory already present"},

		{"a managed inventory without an attempt", "UPDATE inventories SET attempt = NULL, auth_mode = NULL" + second, "inventories_imported_or_attempted"},
		{"a managed listing under way without an attempt", "UPDATE inventories SET attempt = NULL, auth_mode = NULL" + running, "inventories_imported_or_attempted"},
		{"an attempt without an auth mode", "UPDATE inventories SET auth_mode = NULL" + running, "inventories_imported_or_attempted"},
		{"a committed inventory with an attempt", committedInventory(3, "received", "'pending'", "attempt, auth_mode", "1, 'signed'"), "inventories_kept_elsewhere"},
		{"an external inventory under way at no location", committedInventory(3, "external", "'pending'", "location", "NULL"), "inventories_kept_elsewhere"},
		{"a received inventory under way at a location", committedInventory(3, "received", "'pending'", "location", "'/copy'"), "inventories_kept_elsewhere"},
		{"a completed external inventory without a manifest", committedInventory(3, "external", "'completed'", "location, finished_at, coverage, file_count, observed_from, observed_at", "'/copy', 2, 'full', 4, 1, 2"), "inventories_completed_has_result"},
		{"a completed received inventory without a result", committedInventory(3, "received", "'completed'", "finished_at", "2"), "inventories_completed_has_result"},
		{"a committed inventory under way with a manifest", committedInventory(3, "received", "'running'", "attempt_started_at, manifest_sha256", "1, "+digest("dd")), "inventories_completed_has_result"},
		{"a committed inventory that failed without an error", committedInventory(3, "received", "'failed'", "finished_at", "2"), "inventories_failure"},
		{"a second live inventory, a committed one", committedInventory(1, "received", "'pending'", "stage", "NULL"), "inventory already present"},

		{"another storage's inventory in use", "UPDATE inventory_selections SET inventory_pk = 3, manifest_sha256 = " + digest("cc"), "FOREIGN KEY constraint failed"},
		{"an inventory in use at another manifest", "UPDATE inventory_selections SET manifest_sha256 = " + digest("bb"), "FOREIGN KEY constraint failed"},
		{"an inventory in use at the last one's manifest", "UPDATE inventory_selections SET inventory_pk = 2", "FOREIGN KEY constraint failed"},
		{"a running inventory in use", "UPDATE inventory_selections SET inventory_pk = 4", "an inventory in use has published_at"},
		{"a running inventory in use without a manifest", "UPDATE inventory_selections SET inventory_pk = 4, manifest_sha256 = NULL", "an inventory in use has published_at"},
		{"an inventory in use of a storage that is none", "INSERT INTO inventory_selections (storage_pk, inventory_pk, manifest_sha256, put_in_use_at) VALUES (9, 2, " + digest("bb") + ", 0)", "FOREIGN KEY constraint failed"},
		{"the inventory in use deleted", "DELETE FROM inventories" + first, "FOREIGN KEY constraint failed"},
	} {
		t.Run(write.name, func(t *testing.T) {
			err := acceptedThenUndone(t.Context(), store, write.statement)
			if err == nil || !strings.Contains(err.Error(), write.rule) {
				t.Errorf("%s = %v, want it refused by %s", write.statement, err, write.rule)
			}
		})
	}

	execAll(t, store.db, "UPDATE inventories SET manifest_sha256 = "+digest("ee")+first)
	if got := queryLines(t, store.db, "SELECT lower(hex(manifest_sha256)) FROM inventory_selections"); len(got) != 1 || got[0] != strings.Repeat("ee", 32) {
		t.Errorf("manifest in use after a new version = %v, want the new version's", got)
	}
}
