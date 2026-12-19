// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"regexp"
	"strings"
	"testing"
)

// createdLast matches an inventory row that ends at CREATED's age, after COVERAGE.
var createdLast = regexp.MustCompile(`full +\S+ ago *$`)

// TestNullLocationsAsAReadOnlyServerSendsThem reads the answers of a
// read-only server, which sends home_path, an inventory's location and
// inventory_use.location as null: status prints the endpoint alone on its
// Record line, text leaves out each location line, TSV prints \N, and
// status -o json keeps home_path, null.
func TestNullLocationsAsAReadOnlyServerSendsThem(t *testing.T) {
	t.Chdir(t.TempDir())
	inventory := strings.Replace(standInInUse, `"location": "/home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0"`, `"location": null`, 1)
	storage := strings.TrimSuffix(standInWork, "}") + `,"inventory_id":"` + standInInventoryID + `",` + strings.Replace(inventoryReceipt, `"location":"s3://example/listing?sig=PRIVATE"`, `"location":null`, 1) + "}"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":       {ok(`{"home_path":null,"own_machine":` + standInMachine + `,"default_machine_slug":null,"server":{"features":[],"read_only":true}}`)},
		inventoryRoute:             {ok(inventory)},
		inventoriesRoute:           {ok(`{"items":[` + inventory + `],"next_cursor":null,"total":1}`)},
		workByID:                   {ok(storage)},
		"GET /api/v1/storage/work": {ok(storage)},
	})

	runAgainst(t, server, "status").check(t, commandRun{stdout: "Record:   " + server.URL + "\n" +
		"Machine:  devbox (the server's machine)\n" +
		"Here:     not in a recorded Filesystem\n"})
	if run := runAgainst(t, server, "status", "-o", "json"); run.exit != 0 || !strings.Contains(run.stdout, `"home_path": null`) {
		t.Errorf("status -o json: %+v, want home_path null", run)
	}

	if run := runAgainst(t, server, "inventory", "show", standInInventoryID); run.exit != 0 || strings.Contains(run.stdout, "Location") {
		t.Errorf("inventory show: %+v, want no Location line", run)
	}
	run := runAgainst(t, server, "inventory", "list", "-o", "tsv", "--no-header")
	if fields := strings.Split(strings.TrimSuffix(run.stdout, "\n"), "\t"); run.exit != 0 || len(fields) != 14 || fields[11] != `\N` {
		t.Errorf("inventory list -o tsv: %+v, want location \\N", run)
	}
	run = runAgainst(t, server, "inventory", "list", "-o", "wide")
	// The row's last words are the age in CREATED, whatever today is: LOCATION, last, is empty.
	if lines := strings.Split(run.stdout, "\n"); run.exit != 0 || len(lines) != 3 || !strings.HasSuffix(lines[0], "LOCATION") || !createdLast.MatchString(lines[1]) {
		t.Errorf("inventory list -o wide: %+v, want LOCATION empty", run)
	}

	if run := runAgainst(t, server, "storage", "show", "work"); run.exit != 0 || strings.Contains(run.stdout, "Inventory location") || !strings.Contains(run.stdout, "Inventory digest") {
		t.Errorf("storage show: %+v, want no Inventory location line", run)
	}
}

// TestStatusThroughAReadOnlyServerOffersNoFirstCommand checks that status,
// through a read-only server whose record has no machine yet, does not offer
// machine mounts, which that server refuses.
func TestStatusThroughAReadOnlyServerOffersNoFirstCommand(t *testing.T) {
	t.Chdir(t.TempDir())
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record": {ok(`{"home_path":null,"own_machine":null,"default_machine_slug":null,"server":{"features":[],"read_only":true}}`)},
	})

	runAgainst(t, server, "status").check(t, commandRun{stdout: "Record:   " + server.URL + "\n" +
		"Machine:  none yet\n" +
		"Here:     not in a recorded Filesystem\n"})
}
