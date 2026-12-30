// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"regexp"
	"strings"
	"testing"
)

// TestReadOnlyServerRefusals runs commands through a server that serves
// its record read-only, against a storage with no inventory in use: a
// write is refused in the server's words; ls, du and patterns, with no
// flag, name no source, so the server answers INVENTORY_REQUIRED and the
// command says the storage has no inventory in use, with no step to read
// it live or take an inventory, which the server refuses; and ls --live
// is refused as read-only. Each read sends source=live exactly when --live
// is given: a storage that lists live is still read from its inventory. That the server refuses before it reads or
// writes is server/read_only_test.go's (TestReadOnlyRefusesBeforeReading,
// TestReadOnlyListsNoStorageLive).
func TestReadOnlyServerRefusals(t *testing.T) {
	const work = "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0"
	storage := `{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem", "live_listing": true, "inventory_id": null, "filesystem": {"path": "/mnt/work", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	noInventory := refusal(409, "INVENTORY_REQUIRED", `{"reason": "no_inventory", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0"}`)
	const noInventoryText = "error: work has no inventory in use\n"

	for _, test := range []struct {
		args  []string
		route string
		// answer is what route answers.
		answer standInAnswer
		// query is the query string route is sent.
		query  string
		stderr string
	}{
		{[]string{"tag", "work:atlas", "team=atlas"}, "PATCH " + work + "/path", standInAnswer{403, `{"error": {"code": "READ_ONLY", "details": {"reason": "operation"}, "message": "This Varve server is read-only.", "request_id": null}}`}, "path=atlas", "error: This Varve server is read-only.\n"},
		{[]string{"ls", "work:"}, "GET " + work + "/entries", noInventory, "path=", noInventoryText + "  to list the registered paths at or under this folder: varve paths work:\n"},
		{[]string{"du", "work:"}, "GET " + work + "/usage", noInventory, "path=&depth=1", noInventoryText},
		{[]string{"patterns", "work:"}, "GET " + work + "/path-patterns", noInventory, "path=", noInventoryText},
		{[]string{"ls", "work:", "--live"}, "GET " + work + "/entries", standInAnswer{403, `{"error": {"code": "READ_ONLY", "details": {"reason": "live_read"}, "message": "This Varve server is read-only and reads no storage live.", "request_id": null}}`}, "path=&source=live", "error: This Varve server is read-only and reads no storage live.\n"},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/record":                       {ok(`{"home_path": null, "own_machine": ` + standInMachine + `, "server": {"features": ["query.groups", "path-patterns"], "read_only": true}}`)},
				"GET /api/v1/storage/work":                 {ok(storage)},
				"GET " + work:                              {ok(storage)},
				"GET /api/v1/machines/" + fixtureMachineID: {ok(standInMachine)},
				"POST /api/v1/paths/query":                 {ok(`{"items": [], "next_cursor": null, "total": 0, "groups": {}}`)},
				test.route:                                 {test.answer},
			})

			runAgainst(t, server, test.args...).check(t, commandRun{stderr: test.stderr, exit: 1})
			if sent := stand.queries(test.route); len(sent) != 1 || sent[0] != test.query {
				t.Errorf("%s sent %q, want once %q", test.route, sent, test.query)
			}
		})
	}
}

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

	runAgainst(t, server, "inventory", "show", standInInventoryID).check(t, commandRun{stdout: "ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
		"Storage:      work\n" +
		"Origin:       server\n" +
		"Files kept:   in record\n" +
		"Refreshable:  yes\n" +
		"Status:       completed\n" +
		"In use:       yes\n" +
		"Attempt:      1\n" +
		"Created:      2026-11-24 02:58 UTC\n" +
		"Ended:        2026-11-24 03:10 UTC\n" +
		"Coverage:     full\n" +
		"Files:        48,210\n" +
		"On disk:      —\n" +
		"Size:         1.2 TiB\n" +
		"Listed:       2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n"})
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
