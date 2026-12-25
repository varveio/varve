// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

const (
	inventoryListTSVHeader = "id\tstorage_id\tscope_prefix\tstatus\torigin\tin_use\tresult.file_count\tresult.size_bytes\tfinished_at\tresult.coverage\tcreated_at\tlocation\tresult.unsized_files\tresult.unmeasured_entries\n"
	inventoryTSVItem       = `{"id":"inv_d6jf8q0fctc5g3p2m7k0","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","status":"completed","origin":"imported","files_kept":"in_place","refreshable":false,"location":"s3://example/listing?sig=PRIVATE","created_at":"2026-11-19T14:00:00Z","finished_at":"2026-11-19T14:00:00Z","stored_bytes":3145728,"in_use":true,"result":{"coverage":"full","file_count":3,"size_bytes":12,"unsized_files":0,"listing_finished_at":"2026-11-19T12:00:00Z","artifact_state":"available"}}`
	singleInventoryTSVRow  = standInInventoryID + "\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\tcompleted\timported\ttrue\t3\t12\t2026-11-19T14:00:00.000000000Z\tfull\t2026-11-19T14:00:00.000000000Z\ts3://example/listing?sig=PRIVATE\t0\t0\n"
)

// TestInventoryTSV checks that each inventory command prints -o tsv as
// inventory list prints its rows, and inventory use as storage list
// prints its rows: the header, then the row; the row alone with
// --no-header.
func TestInventoryTSV(t *testing.T) {
	const cancelRoute = "POST /api/v1/inventories/" + standInInventoryID + "/cancel"
	const canceling = `{"id":"` + standInInventoryID + `","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","status":"canceling","origin":"server","files_kept":"in_record","refreshable":false,"in_use":false,"scope_prefix":null,"result":null,"created_at":"2026-11-19T14:00:00Z","location":"/runs/\ta"}`
	notSummed := strings.Replace(strings.Replace(inventoryTSVItem, `"fs_d6jc2s8fctc5g3p2m7g0"`, `"bk_d6jc2u0fctc5g3p2m7hg"`, 1), `"size_bytes":12,"unsized_files":0`, `"size_bytes":null,"unsized_files":null`, 1)

	for _, test := range []struct {
		name        string
		routes      map[string][]standInAnswer
		args        []string
		header, row string
	}{
		{
			name:   "list",
			routes: map[string][]standInAnswer{inventoriesRoute: {ok(`{"items":[` + inventoryTSVItem + `],"next_cursor":null,"total":1}`)}},
			args:   []string{"list"},
			header: inventoryListTSVHeader, row: singleInventoryTSVRow,
		},
		{
			name:   "show",
			routes: map[string][]standInAnswer{inventoryRoute: {ok(inventoryTSVItem)}},
			args:   []string{"show", standInInventoryID},
			header: inventoryListTSVHeader, row: singleInventoryTSVRow,
		},
		{
			name:   "show, lengths not summed",
			routes: map[string][]standInAnswer{inventoryRoute: {ok(notSummed)}},
			args:   []string{"show", standInInventoryID},
			header: inventoryListTSVHeader,
			row:    standInInventoryID + "\tbk_d6jc2u0fctc5g3p2m7hg\t\\N\tcompleted\timported\ttrue\t3\t\\N\t2026-11-19T14:00:00.000000000Z\tfull\t2026-11-19T14:00:00.000000000Z\ts3://example/listing?sig=PRIVATE\t\\N\t0\n",
		},
		{
			name:   "import",
			routes: map[string][]standInAnswer{commitInventoryRoute: {{201, started(inventoryTSVItem)}}},
			args:   []string{"import", "work", "s3://example/listing"},
			header: inventoryListTSVHeader, row: singleInventoryTSVRow,
		},
		{
			name:   "create --no-wait",
			routes: map[string][]standInAnswer{"POST /api/v1/storage/work/inventories": {{201, started(inventoryTSVItem)}}},
			args:   []string{"create", "work", "--no-wait"},
			header: inventoryListTSVHeader, row: singleInventoryTSVRow,
		},
		{
			name:   "resume --no-wait",
			routes: map[string][]standInAnswer{"POST /api/v1/inventories/" + standInInventoryID + "/resume": {ok(changedInventory(inventoryTSVItem, true))}},
			args:   []string{"resume", standInInventoryID, "--no-wait"},
			header: inventoryListTSVHeader, row: singleInventoryTSVRow,
		},
		{
			name:   "cancel, a tab in the location",
			routes: map[string][]standInAnswer{cancelRoute: {ok(changedInventory(canceling, true))}},
			args:   []string{"cancel", standInInventoryID},
			header: inventoryListTSVHeader,
			row:    standInInventoryID + "\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\tcanceling\tserver\tfalse\t\\N\t\\N\t\\N\t\\N\t2026-11-19T14:00:00.000000000Z\t/runs/\\ta\t\\N\t\\N\n",
		},
		{
			name:   "use",
			routes: map[string][]standInAnswer{inventoryRoute: {ok(standInNotUsed)}, useInventoryRoute: {ok(storageWithInventoryReceipt)}},
			args:   []string{"use", standInInventoryID},
			header: storageListTSVHeader,
			row:    "work\tfilesystem\t\t\\N\tfs_d6jc2s8fctc5g3p2m7g0\t\t\\N\tfalse\tinv_d6jf8q0fctc5g3p2m7k0\t\\N\t\\N\t\\N\t\\N\t\\N\tfalse\t0001-01-01T00:00:00.000000000Z\t0001-01-01T00:00:00.000000000Z\t\\N\t\\N\t\\N\t\\N\ttwo\t" + storageReceiptDigest + "\t2026-11-25T12:23:40.000000000Z\t2026-11-26T08:15:01.000000000Z\t\\N\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, _ := serveRoutes(t, test.routes)
			args := append([]string{"inventory"}, test.args...)
			runAgainst(t, server, append(args, "-o", "tsv")...).check(t, commandRun{stdout: test.header + test.row})
			runAgainst(t, server, append(args, "-o", "tsv", "--no-header")...).check(t, commandRun{stdout: test.row})
		})
	}
}
