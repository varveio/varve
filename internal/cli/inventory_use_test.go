// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestInventoryUse checks the updateStorage inventory use sends, the
// receipt it prints and how it says a refusal.
func TestInventoryUse(t *testing.T) {
	const sent = useInventoryRoute + ` {"inventory_id":"inv_d6jf8q0fctc5g3p2m7k0"}`
	notUsable := func(reason string) standInAnswer {
		return refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "`+reason+`"}`)
	}

	for _, test := range []struct {
		name      string
		inventory string
		answer    standInAnswer
		args      []string
		want      commandRun
		// json, when set, is what -o json prints, compared as JSON.
		json string
	}{
		{
			name:      "put in use",
			inventory: standInNotUsed,
			answer:    ok(storageWithInventoryReceipt),
			want:      commandRun{stdout: "Using inv_d6jf8q0fctc5g3p2m7k0 for work\n" + storageReceiptWithSpace},
		},
		{
			name:      "put in use, -o json",
			inventory: standInNotUsed,
			answer:    ok(storageWithInventoryReceipt),
			args:      []string{"-o", "json"},
			json:      storageWithInventoryReceipt,
		},
		{
			name:      "a receipt with no volume space",
			inventory: standInNotUsed,
			answer:    ok(strings.TrimSuffix(standInWork, "}") + "," + inventoryReceipt + "}"),
			want: commandRun{stdout: "Using " + standInInventoryID + " for work\n" +
				"Inventory location:   s3://example/listing?sig=PRIVATE\n" +
				"Inventory digest:     sha256:9b\n" +
				"Inventory published:  2026-11-19 14:00 UTC\n" +
				"In use since:         2026-11-20 14:00 UTC\n"},
		},
		{
			name:      "refused: not completed",
			inventory: standInFailedWork,
			answer:    notUsable("not_completed"),
			want:      commandRun{stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be put in use: it is not completed\n", exit: 1},
		},
		{
			name:      "refused: unreadable",
			inventory: standInNotUsed,
			answer:    notUsable("unreadable"),
			want:      commandRun{stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be put in use: its listing cannot be used as it is\n", exit: 1},
		},
		{
			name:      "refused: index limit",
			inventory: standInNotUsed,
			answer:    notUsable("index_too_large"),
			want:      commandRun{stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be put in use: its listing's key indexes need more memory than a read keeps\n", exit: 1},
		},
		{
			name:      "refused: a listing not kept to one filesystem",
			inventory: standInNotUsed,
			answer:    notUsable("not_one_filesystem"),
			want: commandRun{
				stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be put in use: its listing was not kept to one filesystem\n" +
					"  to use it: list work again kept to one filesystem (swath list --one-file-system)\n",
				exit: 1,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				inventoryRoute:    {ok(test.inventory)},
				useInventoryRoute: {test.answer},
				workByID:          {ok(standInWork)},
			})

			got := runAgainst(t, server, append([]string{"inventory", "use", standInInventoryID}, test.args...)...)
			if test.json != "" {
				if !sameJSON(t, got.stdout, test.json) {
					t.Errorf("stdout = %s, want %s", got.stdout, test.json)
				}
				got.stdout = ""
			}
			got.check(t, test.want)
			sameWrites(t, stand, sent)
		})
	}
}

// TestInventoryCancel checks the receipt of inventory cancel: the line
// of what it did, the inventory's line, and its fields as inventory show
// prints them, the storage named as the record names it.
func TestInventoryCancel(t *testing.T) {
	const cancelRoute = "POST /api/v1/inventories/" + standInInventoryID + "/cancel"
	disk := testtemp.NewDisk(t)
	canceling := strings.Replace(standInRunning, `"running"`, `"canceling"`, 1)

	for _, test := range []struct {
		name   string
		answer string
		// unnamed answers the storage as a Filesystem with no slug,
		// mounted on the disk at a path that holds a query string.
		unnamed bool
		stdout  string
	}{
		{
			name:   "a stop requested, the location escaped",
			answer: changedInventory(strings.TrimSuffix(canceling, "}")+`, "location": "/fixtures/\u001b\t‮listing"}`, true),
			stdout: "Requested stop of " + standInInventoryID + "\n" +
				"inv_d6jf8q0fctc5g3p2m7k0 canceling\n" +
				"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:    work\n" +
				"Ownership:  managed\n" +
				"Status:     canceling\n" +
				"In use:     no\n" +
				"Location:   /fixtures/\\u{1B}\\u{9}\\u{202E}listing\n" +
				"Created:    0001-01-01 00:00 UTC\n",
		},
		{
			name:    "stopping already, of a storage with no slug",
			answer:  changedInventory(canceling, false),
			unnamed: true,
			stdout: standInInventoryID + " is stopping already; nothing changed\n" +
				standInInventoryID + " canceling\n" +
				"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:    devbox:" + disk.Path + "?sig=REVIEW_FIXTURE\n" +
				"Ownership:  managed\n" +
				"Status:     canceling\n" +
				"In use:     no\n" +
				"Created:    0001-01-01 00:00 UTC\n",
		},
		{
			name:   "not active: a completed result is kept",
			answer: changedInventory(`{"id":"`+standInInventoryID+`","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","status":"completed","ownership":"managed","in_use":true,"scope_prefix":null,"location":"/runs/a","created_at":"2026-11-24T02:58:07Z","attempt":1,"attempt_started_at":"2026-11-24T02:58:08Z","finished_at":"2026-11-24T03:10:04Z","result":{"coverage":"truncated","file_count":18,"size_bytes":512,"allocated_bytes":null,"listing_started_at":"2026-11-24T02:58:08Z","listing_finished_at":"2026-11-24T03:10:00Z","manifest_digest":"sha256:41c7d09e2b6a5f8830e1c4b7a9d2f6053b8e7c1a4d0f9e2b6c5a8371d4e0f9b6","artifact_state":"available"}}`, false),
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
		},
		{
			name:   "not active: a stop requested, in the contract's order",
			answer: changedInventory(`{"id":"`+standInInventoryID+`","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","ownership":"managed","status":"canceled","in_use":false,"location":"/runs/a","attempt":1,"created_at":"2026-11-24T02:58:07Z","finished_at":"2026-11-24T03:10:04Z","cancel_requested_at":"2026-11-24T03:09:45Z","result":null,"error":null}`, false),
			stdout: standInInventoryID + " is not active; nothing changed\n" +
				standInInventoryID + " canceled\n" +
				"ID:              " + standInInventoryID + "\n" +
				"Storage:         work\n" +
				"Ownership:       managed\n" +
				"Status:          canceled\n" +
				"In use:          no\n" +
				"Location:        /runs/a\n" +
				"Attempt:         1\n" +
				"Created:         2026-11-24 02:58 UTC\n" +
				"Ended:           2026-11-24 03:10 UTC\n" +
				"Stop requested:  2026-11-24 03:09 UTC\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := map[string][]standInAnswer{workByID: {ok(standInWork)}}
			if test.unnamed {
				routes = unnamedRoutes(t, disk.Path+"?sig=REVIEW_FIXTURE")
			}
			routes[cancelRoute] = []standInAnswer{ok(test.answer)}
			server, stand := serveRoutes(t, routes)

			runAgainst(t, server, "inventory", "cancel", standInInventoryID).check(t, commandRun{stdout: test.stdout})
			sameWrites(t, stand, cancelRoute)
		})
	}
}
