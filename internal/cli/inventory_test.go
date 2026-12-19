// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// The inventory commands are tested against a stand-in server: every
// inventories operation answers 501 on the server today, so no test goes
// through the production constructor yet.

const (
	inventoryRoute    = "GET /api/v1/inventories/" + standInInventoryID
	workByID          = "GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0"
	standInInUse      = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "ownership": "managed", "status": "completed", "in_use": true, "location": "/home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0", "attempt": 1, "created_at": "2026-11-24T02:58:07.000000000Z", "finished_at": "2026-11-24T03:10:04.000000000Z", "result": {"coverage": "full", "file_count": 48210, "size_bytes": 1318554959872, "allocated_bytes": null, "unsized_files": 0, "listing_started_at": "2026-11-24T02:58:07.000000000Z", "listing_finished_at": "2026-11-24T03:10:00.000000000Z", "manifest_digest": "sha256:9b"}, "error": null, "use_error": null}`
	standInFailedWork = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "ownership": "managed", "status": "failed", "in_use": false, "created_at": "2026-11-24T02:58:07.000000000Z", "finished_at": "2026-11-24T03:00:00.000000000Z", "result": null, "error": {"code": "LISTING_FAILED", "message": "the disk went away", "details": {}, "request_id": null}, "use_error": null}`
	standInExternal   = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "ownership": "external", "status": "completed", "in_use": false, "location": "s3://example-inventories/work/", "result": {"coverage": "full", "file_count": 3, "size_bytes": 12}, "error": null, "use_error": null}`
)

func TestInventoryList(t *testing.T) {
	const listRoute = "GET /api/v1/inventories"
	page := `{"items": [` + standInRunning + `, ` + standInInUse + `], "next_cursor": null, "total": 2}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		listRoute: {ok(page)},
		workByID:  {ok(standInWork)},
	})

	tsv := "id\tstorage_id\tscope_prefix\tstatus\townership\tin_use\tresult.file_count\tresult.size_bytes\tfinished_at\tresult.coverage\tcreated_at\tlocation\tresult.unsized_files\tresult.unmeasured_entries\n" +
		"inv_d6jf8q0fctc5g3p2m7k0\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\trunning\tmanaged\tfalse\t\\N\t\\N\t\\N\t\\N\t0001-01-01T00:00:00.000000000Z\t\\N\t\\N\t\\N\n" +
		"inv_d6jf8q0fctc5g3p2m7k0\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\tcompleted\tmanaged\ttrue\t48210\t1318554959872\t2026-11-24T03:10:04.000000000Z\tfull\t2026-11-24T02:58:07.000000000Z\t/home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0\t0\t0\n"
	runAgainst(t, server, "inventory", "list", "work", "--status", "completed", "-o", "tsv").check(t, commandRun{stdout: tsv})
	if got := stand.queries(listRoute); len(got) != 1 || got[0] != "storage=work&status=completed" {
		t.Errorf("listInventories was sent %q", got)
	}

	got := runAgainst(t, server, "inventory", "list")
	lines := strings.Split(got.stdout, "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "ID ") || !strings.Contains(lines[0], "IN-USE") ||
		!strings.Contains(lines[1], " work ") || !strings.Contains(lines[1], " — ") ||
		!strings.Contains(lines[2], " yes ") || !strings.Contains(lines[2], " 48,210 ") || !strings.Contains(lines[2], " — ") {
		t.Errorf("table = %q", got.stdout)
	}
}

func TestInventoryShow(t *testing.T) {
	t.Run("its lines", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(standInInUse)}, workByID: {ok(standInWork)}})
		runAgainst(t, server, "inventory", "show", standInInventoryID).check(t, commandRun{stdout: "" +
			"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
			"Storage:    work\n" +
			"Ownership:  managed\n" +
			"Status:     completed\n" +
			"In use:     yes\n" +
			"Location:   /home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0\n" +
			"Attempt:    1\n" +
			"Created:    2026-11-24 02:58 UTC\n" +
			"Ended:      2026-11-24 03:10 UTC\n" +
			"Coverage:   full\n" +
			"Files:      48,210\n" +
			"On disk:    —\n" +
			"Size:       1.2 TiB\n" +
			"Listed:     2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n",
		})
	})

	t.Run("the progress of a running listing", func(t *testing.T) {
		running := strings.Replace(standInRunning, `"progress": null`, `"progress": {"entry_count": 1503, "size_bytes": 2048}`, 1)
		server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(running)}, workByID: {ok(standInWork)}})
		got := runAgainst(t, server, "inventory", "show", standInInventoryID)
		if got.exit != 0 || !strings.Contains(got.stdout, "Progress:   1,503 entries, — on disk\n") {
			t.Errorf("exit %d, stdout %q, stderr %q; want the line Progress: 1,503 entries", got.exit, got.stdout, got.stderr)
		}
	})

	t.Run("--wait on a listing that failed", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(standInRunning), ok(standInFailedWork)}, workByID: {ok(standInWork)}})
		got := runAgainst(t, server, "inventory", "show", standInInventoryID, "--wait")
		if got.exit != 1 || got.stderr != "" || !strings.Contains(got.stdout, "Status:     failed\n") || !strings.Contains(got.stdout, "Error:      the disk went away\n") {
			t.Errorf("exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
		}
	})

	t.Run("--wait: completed and not put in use exits 1", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(standInRunning), ok(standInNotUsed)}, workByID: {ok(standInWork)}})
		got := runAgainst(t, server, "inventory", "show", standInInventoryID, "--wait", "-o", "json")
		var shown struct {
			Status   string `json:"status"`
			UseError *struct {
				Message string `json:"message"`
			} `json:"use_error"`
		}
		if err := json.Unmarshal([]byte(got.stdout), &shown); err != nil || shown.Status != "completed" || shown.UseError == nil || got.exit != 1 || got.stderr != "" {
			t.Errorf("exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
		}
	})

	t.Run("not found", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {refusal(404, "INVENTORY_NOT_FOUND", `{"inventory": "inv_d6jf8q0fctc5g3p2m7k0"}`)}})
		runAgainst(t, server, "inventory", "show", standInInventoryID).check(t, commandRun{
			stderr: "error: no inventory has the ID inv_d6jf8q0fctc5g3p2m7k0\n  to see what is recorded: varve inventory list\n",
			exit:   1,
		})
	})

	t.Run("a word that is no INVENTORY", func(t *testing.T) {
		stdout, stderr, exit := runCommand(t, []string{"inventory", "show", "work"})
		commandRun{stdout, stderr, exit}.check(t, commandRun{
			stderr: "error: \"work\" is not an INVENTORY (inv_…)\n  see: varve inventory show --help\n",
			exit:   2,
		})
	})
}

// TestInventoryListTSVColumns holds inventory list's tsv to the contract's
// columns, PREFIX after STORAGE, whether the page is empty or not: a reader
// takes a value by its position.
func TestInventoryListTSVColumns(t *testing.T) {
	const listRoute = "GET /api/v1/inventories"
	const header = "id\tstorage_id\tscope_prefix\tstatus\townership\tin_use\tresult.file_count\tresult.size_bytes\tfinished_at\tresult.coverage\tcreated_at\tlocation\tresult.unsized_files\tresult.unmeasured_entries\n"
	onePrefix := strings.Replace(standInInUse, `"ownership"`, `"scope_prefix": "LAB/data", "ownership"`, 1)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		listRoute: {
			ok(`{"items": [], "next_cursor": null, "total": 0}`),
			ok(`{"items": [` + onePrefix + `], "next_cursor": null, "total": 1}`),
		},
	})

	runAgainst(t, server, "inventory", "list", "-o", "tsv").check(t, commandRun{stdout: header})

	runAgainst(t, server, "inventory", "list", "-o", "tsv").check(t, commandRun{stdout: header +
		"inv_d6jf8q0fctc5g3p2m7k0\tfs_d6jc2s8fctc5g3p2m7g0\tLAB/data\tcompleted\tmanaged\ttrue\t48210\t1318554959872\t2026-11-24T03:10:04.000000000Z\tfull\t2026-11-24T02:58:07.000000000Z\t/home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0\t0\t0\n"})
}

func TestInventoriesListFollowsPagesAndFilters(t *testing.T) {
	const listRoute = "GET /api/v1/inventories"
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		listRoute: {
			ok(`{"items":[` + standInFailedWork + `],"next_cursor":"next","total":2}`),
			ok(`{"items":[` + standInInUse + `],"next_cursor":null,"total":2}`),
		},
		workByID: {ok(standInWork)},
	})

	got := runAgainst(t, server, "inventory", "list", "work", "--all", "--status", "failed", "--status", "completed")
	if got.exit != 0 || !strings.Contains(got.stdout, "failed") || !strings.Contains(got.stdout, "completed") || !strings.Contains(got.stdout, "IN-USE") {
		t.Fatalf("list: exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
	}

	want := []string{"storage=work&status=failed&status=completed", "storage=work&status=failed&status=completed&cursor=next"}
	if queries := stand.queries(listRoute); !slices.Equal(queries, want) {
		t.Errorf("listInventories queries = %q, want %q", queries, want)
	}
}
