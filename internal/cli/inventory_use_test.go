// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

func TestInventoryUse(t *testing.T) {
	const patchRoute = "PATCH /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0"
	used := storageWithInventoryReceipt

	t.Run("put in use", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(standInNotUsed)}, patchRoute: {ok(used)}})
		runAgainst(t, server, "inventory", "use", standInInventoryID).check(t, commandRun{stdout: "Using inv_d6jf8q0fctc5g3p2m7k0 for work\n" + storageReceiptWithSpace})
		sameWrites(t, stand, patchRoute+` {"inventory_id":"inv_d6jf8q0fctc5g3p2m7k0"}`)

		got := runAgainst(t, server, "inventory", "use", standInInventoryID, "-o", "json")
		if got.exit != 0 || !sameJSON(t, got.stdout, used) {
			t.Errorf("JSON: exit %d, stdout %q", got.exit, got.stdout)
		}
	})

	t.Run("refused", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			inventoryRoute: {ok(standInFailedWork)},
			patchRoute:     {refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "not_completed"}`)},
			workByID:       {ok(standInWork)},
		})
		runAgainst(t, server, "inventory", "use", standInInventoryID).check(t, commandRun{
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be put in use: it is not completed\n",
			exit:   1,
		})
	})

	t.Run("unreadable", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			inventoryRoute: {ok(standInNotUsed)},
			patchRoute:     {refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "unreadable"}`)},
			workByID:       {ok(standInWork)},
		})

		runAgainst(t, server, "inventory", "use", standInInventoryID).check(t, commandRun{
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be put in use: its listing cannot be used as it is\n",
			exit:   1,
		})
	})

	t.Run("index limit", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			inventoryRoute: {ok(standInNotUsed)},
			patchRoute:     {refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "index_too_large"}`)},
			workByID:       {ok(standInWork)},
		})

		runAgainst(t, server, "inventory", "use", standInInventoryID).check(t, commandRun{
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be put in use: its listing's key indexes need more memory than a read keeps\n",
			exit:   1,
		})
	})
}

func TestInventoryUseTSVReceipt(t *testing.T) {
	const columns = "\tinventory_use.manifest_digest\tinventory_use.published_at\tinventory_use.put_in_use_at"
	const cells = "\t" + storageReceiptDigest + "\t2026-11-25T12:23:40.000000000Z\t2026-11-26T08:15:01.000000000Z\n"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		inventoryRoute: {ok(standInNotUsed)},
		"PATCH /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0": {ok(storageWithInventoryReceipt)},
		"GET /api/v1/storage":                           {ok(`{"items":[` + storageWithInventoryReceipt + `],"next_cursor":null,"total":1}`)},
	})
	list := runAgainst(t, server, "storage", "list", "-o", "tsv")
	header, row, _ := strings.Cut(list.stdout, "\n")
	if list.exit != 0 || list.stderr != "" || !strings.HasSuffix(header, columns) || !strings.HasSuffix(row, cells) {
		t.Fatalf("storage list TSV lacks exact inventory receipt columns or cells: %+v", list)
	}
	args := []string{"inventory", "use", standInInventoryID, "-o", "tsv"}
	runAgainst(t, server, args...).check(t, commandRun{stdout: list.stdout})
	runAgainst(t, server, append(args, "--no-header")...).check(t, commandRun{stdout: row})
}

func TestInventoryCancel(t *testing.T) {
	const cancelRoute = "POST /api/v1/inventories/" + standInInventoryID + "/cancel"
	canceling := strings.Replace(standInRunning, `"running"`, `"canceling"`, 1)
	canceling = strings.TrimSuffix(canceling, "}") + `, "location": "/fixtures/\u001b\t\u202elisting"}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{cancelRoute: {ok(changedInventory(canceling, true))}, workByID: {ok(standInWork)}})

	runAgainst(t, server, "inventory", "cancel", standInInventoryID).check(t, commandRun{
		stdout: "Requested stop of " + standInInventoryID + "\n" +
			"inv_d6jf8q0fctc5g3p2m7k0 canceling\n" +
			"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
			"Storage:    work\n" +
			"Ownership:  managed\n" +
			"Status:     canceling\n" +
			"In use:     no\n" +
			"Location:   /fixtures/\\u{1B}\\u{9}\\u{202E}listing\n" +
			"Created:    0001-01-01 00:00 UTC\n",
	})
	sameWrites(t, stand, cancelRoute)
}

func TestInventoryCancelPrintsStorageFromLookup(t *testing.T) {
	disk := testtemp.NewDisk(t)

	const cancelRoute = "POST /api/v1/inventories/" + standInInventoryID + "/cancel"
	routes := unnamedRoutes(disk.Path + "?sig=REVIEW_FIXTURE")
	routes[cancelRoute] = []standInAnswer{ok(changedInventory(strings.Replace(standInRunning, `"running"`, `"canceling"`, 1), false))}
	server, _ := serveRoutes(t, routes)

	runAgainst(t, server, "inventory", "cancel", standInInventoryID).check(t, commandRun{
		stdout: standInInventoryID + " is stopping already; nothing changed\n" +
			standInInventoryID + " canceling\n" +
			"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
			"Storage:    devbox:" + disk.Path + "?sig=REVIEW_FIXTURE\n" +
			"Ownership:  managed\n" +
			"Status:     canceling\n" +
			"In use:     no\n" +
			"Created:    0001-01-01 00:00 UTC\n",
	})
}

func TestInventoryCancelKeepsCompletedResult(t *testing.T) {
	const cancelRoute = "POST /api/v1/inventories/" + standInInventoryID + "/cancel"
	const completed = `{"id":"` + standInInventoryID + `","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","status":"completed","ownership":"managed","in_use":true,"scope_prefix":null,"location":"/runs/a","created_at":"2026-11-24T02:58:07Z","attempt":1,"attempt_started_at":"2026-11-24T02:58:08Z","finished_at":"2026-11-24T03:10:04Z","result":{"coverage":"truncated","file_count":18,"size_bytes":512,"allocated_bytes":null,"listing_started_at":"2026-11-24T02:58:08Z","listing_finished_at":"2026-11-24T03:10:00Z","manifest_digest":"sha256:41c7d09e2b6a5f8830e1c4b7a9d2f6053b8e7c1a4d0f9e2b6c5a8371d4e0f9b6","artifact_state":"available"}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		cancelRoute: {ok(changedInventory(completed, false))},
		workByID:    {ok(standInWork)},
	})

	runAgainst(t, server, "inventory", "cancel", standInInventoryID).check(t, commandRun{
		stdout: standInInventoryID + " is not active; nothing changed\n" +
			standInInventoryID + " completed (at least 18 files, — on disk), in use\n" +
			"ID:         " + standInInventoryID + "\n" +
			"Storage:    work\n" +
			"Ownership:  managed\n" +
			"Status:     completed\n" +
			"In use:     yes\n" +
			"Location:   /runs/a\n" +
			"Attempt:    1\n" +
			"Created:    2026-11-24 02:58 UTC\n" +
			"Ended:      2026-11-24 03:10 UTC\n" +
			"Coverage:   truncated\n" +
			"Files:      at least 18\n" +
			"On disk:    —\n" +
			"Size:       512 B\n" +
			"Listed:     2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n" +
			"Artifact:   available\n",
	})
}
