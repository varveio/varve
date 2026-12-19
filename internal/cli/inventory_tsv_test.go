// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const (
	inventoryListTSVHeader = "id\tstorage_id\tscope_prefix\tstatus\townership\tin_use\tresult.file_count\tresult.size_bytes\tfinished_at\tresult.coverage\tcreated_at\tlocation\tresult.unsized_files\tresult.unmeasured_entries\n"
	inventoryTSVItem       = `{"id":"inv_d6jf8q0fctc5g3p2m7k0","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","status":"completed","ownership":"external","location":"s3://example/listing?sig=PRIVATE","created_at":"2026-11-19T14:00:00Z","finished_at":"2026-11-19T14:00:00Z","stored_bytes":3145728,"in_use":true,"result":{"coverage":"full","file_count":3,"size_bytes":12,"unsized_files":0,"listing_finished_at":"2026-11-19T12:00:00Z","artifact_state":"available"}}`
)

func checkInventoryTSV(t *testing.T, server *httptest.Server, header, row string, args ...string) {
	t.Helper()
	args = append(args, "-o", "tsv")
	runAgainst(t, server, args...).check(t, commandRun{stdout: header + row})
	t.Run(args[1]+" without header", func(t *testing.T) {
		runAgainst(t, server, append(args, "--no-header")...).check(t, commandRun{stdout: row})
	})
}

func checkInventoryListRow(t *testing.T, inventory, row string, routes map[string][]standInAnswer, args ...string) {
	t.Helper()
	routes["GET /api/v1/inventories"] = []standInAnswer{ok(`{"items":[` + inventory + `],"next_cursor":null,"total":1}`)}
	server, _ := serveRoutes(t, routes)

	list := runAgainst(t, server, "inventory", "list", "-o", "tsv")
	list.check(t, commandRun{stdout: inventoryListTSVHeader + row})
	runAgainst(t, server, append(args, "-o", "tsv")...).check(t, commandRun{stdout: list.stdout})

	headerless := runAgainst(t, server, "inventory", "list", "-o", "tsv", "--no-header")
	headerless.check(t, commandRun{stdout: row})
	t.Run("without header", func(t *testing.T) {
		runAgainst(t, server, append(args, "-o", "tsv", "--no-header")...).check(t, commandRun{stdout: headerless.stdout})
	})
}

const singleInventoryTSVRow = standInInventoryID + "\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\tcompleted\texternal\ttrue\t3\t12\t2026-11-19T14:00:00.000000000Z\tfull\t2026-11-19T14:00:00.000000000Z\ts3://example/listing?sig=PRIVATE\t0\t0\n"

func TestInventoryImportTSVMatchesList(t *testing.T) {
	checkInventoryListRow(t, inventoryTSVItem, singleInventoryTSVRow,
		map[string][]standInAnswer{importInventoryRoute: {{201, started(inventoryTSVItem)}}},
		"inventory", "import", "work", "/runs/a")
}

func TestInventoryShowTSVMatchesList(t *testing.T) {
	checkInventoryListRow(t, inventoryTSVItem, singleInventoryTSVRow,
		map[string][]standInAnswer{inventoryRoute: {ok(inventoryTSVItem)}},
		"inventory", "show", standInInventoryID)
}

func TestInventoryUseTSVMatchesStorageList(t *testing.T) {
	storage := strings.TrimSuffix(standInWork, "}") + `,"inventory_id":"` + standInInventoryID + `",` + inventoryReceipt + "}"
	before := strings.Replace(inventoryTSVItem, `"in_use":true`, `"in_use":false`, 1)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		inventoryRoute:        {ok(before)},
		useInventoryRoute:     {ok(storage)},
		"GET /api/v1/storage": {ok(`{"items":[` + storage + `],"next_cursor":null,"total":1}`)},
	})
	list := runAgainst(t, server, "storage", "list", "-o", "tsv")
	header, row, _ := strings.Cut(list.stdout, "\n")
	column := slices.Index(strings.Split(header, "\t"), "inventory_id")
	fields := strings.Split(strings.TrimSuffix(row, "\n"), "\t")
	if list.exit != 0 || list.stderr != "" || column < 0 || column >= len(fields) || fields[column] != standInInventoryID {
		t.Fatalf("storage list did not report the selected inventory: %+v", list)
	}

	runAgainst(t, server, "storage", "list", "-o", "tsv", "--no-header").check(t, commandRun{stdout: row})
	checkInventoryTSV(t, server, header+"\n", row, "inventory", "use", standInInventoryID)
}

func TestInventoryCancelTSVMatchesList(t *testing.T) {
	const inventory = `{"id":"` + standInInventoryID + `","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","status":"canceling","ownership":"managed","in_use":false,"scope_prefix":null,"result":null,"created_at":"2026-11-19T14:00:00Z","location":"/runs/a"}`
	const row = standInInventoryID + "\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\tcanceling\tmanaged\tfalse\t\\N\t\\N\t\\N\t\\N\t2026-11-19T14:00:00.000000000Z\t/runs/a\t\\N\t\\N\n"
	checkInventoryListRow(t, inventory, row,
		map[string][]standInAnswer{"POST /api/v1/inventories/" + standInInventoryID + "/cancel": {ok(changedInventory(inventory, true))}},
		"inventory", "cancel", standInInventoryID)
}

func TestInventoryCreateAndResumeTSVExactRowsAndNoHeader(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage/work/inventories":                      {{201, started(inventoryTSVItem)}},
		"POST /api/v1/inventories/" + standInInventoryID + "/resume": {ok(changedInventory(inventoryTSVItem, true))},
	})
	checkInventoryTSV(t, server, inventoryListTSVHeader, singleInventoryTSVRow, "inventory", "create", "work", "--no-wait")
	checkInventoryTSV(t, server, inventoryListTSVHeader, singleInventoryTSVRow, "inventory", "resume", standInInventoryID, "--no-wait")
}
