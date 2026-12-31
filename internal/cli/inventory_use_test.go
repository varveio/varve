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
			name:      "refused: a listing only the client reads",
			inventory: standInNotUsed,
			answer:    refusal(409, "INVENTORY_NOT_USABLE", clientListingDetails),
			want: commandRun{stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be put in use: its listing is in archive, which only the client reads\n" +
				clientListingSteps, exit: 1},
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
				archiveByID:       {ok(standInArchive)},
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
	analyzing := func(status string) string {
		completed := strings.Replace(standInRunning, `"running"`, `"completed"`, 1)
		return strings.TrimSuffix(completed, "}") + `, "analysis": {"id": "ana_d6jgb1gfctc5g3p2m7l0", "status": "` + status + `", "started_at": "2026-11-26T09:18:40Z", "progress": null, "result": null, "error": null}}`
	}
	const analyzed = standInInventoryID + " completed\n" +
		"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
		"Storage:      work\n" +
		"Origin:       server\n" +
		"Files kept:   in record\n" +
		"Refreshable:  no\n" +
		"Status:       completed\n" +
		"In use:       no\n" +
		"Created:      0001-01-01 00:00 UTC\n"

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
				"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:      work\n" +
				"Origin:       server\n" +
				"Files kept:   in record\n" +
				"Refreshable:  no\n" +
				"Status:       canceling\n" +
				"In use:       no\n" +
				"Location:     /fixtures/\\u{1B}\\u{9}\\u{202E}listing\n" +
				"Created:      0001-01-01 00:00 UTC\n",
		},
		{
			name:    "stopping already, of a storage with no slug",
			answer:  changedInventory(canceling, false),
			unnamed: true,
			stdout: standInInventoryID + " is stopping already; nothing changed\n" +
				standInInventoryID + " canceling\n" +
				"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:      devbox:" + disk.Path + "?sig=REVIEW_FIXTURE\n" +
				"Origin:       server\n" +
				"Files kept:   in record\n" +
				"Refreshable:  no\n" +
				"Status:       canceling\n" +
				"In use:       no\n" +
				"Created:      0001-01-01 00:00 UTC\n",
		},
		{
			name:   "not active: a completed result is kept",
			answer: changedInventory(`{"id":"`+standInInventoryID+`","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","status":"completed","origin":"server","files_kept":"in_record","refreshable":true,"in_use":true,"scope_prefix":null,"location":"/runs/a","created_at":"2026-11-24T02:58:07Z","attempt":1,"attempt_started_at":"2026-11-24T02:58:08Z","finished_at":"2026-11-24T03:10:04Z","result":{"coverage":"truncated","file_count":18,"size_bytes":512,"allocated_bytes":null,"listing_started_at":"2026-11-24T02:58:08Z","listing_finished_at":"2026-11-24T03:10:00Z","manifest_digest":"sha256:41c7d09e2b6a5f8830e1c4b7a9d2f6053b8e7c1a4d0f9e2b6c5a8371d4e0f9b6","artifact_state":"available"}}`, false),
			stdout: standInInventoryID + " is not active; nothing changed\n" +
				standInInventoryID + " completed (at least 18 files, — on disk), in use\n" +
				"ID:           " + standInInventoryID + "\n" +
				"Storage:      work\n" +
				"Origin:       server\n" +
				"Files kept:   in record\n" +
				"Refreshable:  yes\n" +
				"Status:       completed\n" +
				"In use:       yes\n" +
				"Location:     /runs/a\n" +
				"Attempt:      1\n" +
				"Created:      2026-11-24 02:58 UTC\n" +
				"Ended:        2026-11-24 03:10 UTC\n" +
				"Coverage:     truncated\n" +
				"Files:        at least 18\n" +
				"On disk:      —\n" +
				"Size:         512 B\n" +
				"Listed:       2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n" +
				"Artifact:     available\n",
		},
		{
			name:   "not active: a stop requested, in the contract's order",
			answer: changedInventory(`{"id":"`+standInInventoryID+`","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","origin":"server","files_kept":"in_record","refreshable":false,"status":"canceled","in_use":false,"location":"/runs/a","attempt":1,"created_at":"2026-11-24T02:58:07Z","finished_at":"2026-11-24T03:10:04Z","cancel_requested_at":"2026-11-24T03:09:45Z","result":null,"error":null}`, false),
			stdout: standInInventoryID + " is not active; nothing changed\n" +
				standInInventoryID + " canceled\n" +
				"ID:              " + standInInventoryID + "\n" +
				"Storage:         work\n" +
				"Origin:          server\n" +
				"Files kept:      in record\n" +
				"Refreshable:     no\n" +
				"Status:          canceled\n" +
				"In use:          no\n" +
				"Location:        /runs/a\n" +
				"Attempt:         1\n" +
				"Created:         2026-11-24 02:58 UTC\n" +
				"Ended:           2026-11-24 03:10 UTC\n" +
				"Stop requested:  2026-11-24 03:09 UTC\n",
		},
		{
			name:   "the analysis of a completed inventory",
			answer: changedInventory(analyzing("canceling"), true),
			stdout: "Requested stop of the analysis of " + standInInventoryID + "\n" + analyzed,
		},
		{
			name:   "an analysis that is stopping already",
			answer: changedInventory(analyzing("canceling"), false),
			stdout: "the analysis of " + standInInventoryID + " is stopping already; nothing changed\n" + analyzed,
		},
		{
			name:   "not active: an analysis that has ended",
			answer: changedInventory(analyzing("completed"), false),
			stdout: standInInventoryID + " is not active; nothing changed\n" + analyzed,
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

// TestInventoryCancelWithoutItsServer checks that inventory cancel on the record
// itself says that it cannot see what a server of the record analyzes. That can
// only be the inventory in use of a Bucket.
func TestInventoryCancelWithoutItsServer(t *testing.T) {
	const note = "note: this command cannot see an analysis that a running server makes\n" +
		"  to stop one: varve inventory cancel inv_d6jd41gfctc5g3p2m7j0 --endpoint URL\n"
	inUse := analyzedInventory("null")
	for _, test := range []struct{ name, inventory, want string }{
		{"in use, of a Bucket", inUse, note},
		{"not in use", strings.Replace(inUse, `"in_use": true`, `"in_use": false`, 1), ""},
		{"of a Filesystem", strings.Replace(inUse, "bk_d6jc2u0fctc5g3p2m7hg", "fs_d6jc2s8fctc5g3p2m7g0", 1), ""},
		{"an analysis that this process knows", analyzedInventory(strings.Replace(runningAnalysis, "running", "completed", 1)), ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"POST /api/v1/inventories/inv_d6jd41gfctc5g3p2m7j0/cancel": {ok(changedInventory(test.inventory, false))},
			})
			args := []string{"inventory", "cancel", "inv_d6jd41gfctc5g3p2m7j0"}
			if got := runLocal(t, thisHost(), server, args...); got.exit != 0 || got.stderr != test.want {
				t.Errorf("without a server it notes %q, want %q", got.stderr, test.want)
			}
			if got := runAgainst(t, server, args...); got.exit != 0 || got.stderr != "" {
				t.Errorf("through the server it notes %q, want nothing", got.stderr)
			}
		})
	}
}

const (
	clientListingDetails = `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "unreadable", "cause": "client_reader", "bucket_storage_id": "bk_d6jc2u0fctc5g3p2m7hg"}`
	clientListingSteps   = "  to let the server read it: varve storage edit archive --reader server\n" +
		"  to import a copy: download the listing, then varve inventory import work FOLDER\n" +
		"  to use another inventory: varve inventory list work\n"
)

// TestReadsOfAListingOnlyTheClientReads checks the sentences and steps of the
// reads for a listing in a Bucket whose reader became the client.
func TestReadsOfAListingOnlyTheClientReads(t *testing.T) {
	const (
		inUse = "error: the inventory in use for work cannot be read (inv_d6jf8q0fctc5g3p2m7k0): its listing is in archive, which only the client reads\n"
		named = "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be read here: its listing is in archive, which only the client reads\n"
	)
	refused := refusal(409, "INVENTORY_NOT_USABLE", clientListingDetails)
	for _, test := range []struct{ command, sentence string }{
		{"ls work:", inUse},
		{"du work:", inUse},
		{"refresh work:atlas", inUse},
		{"refresh work:atlas --inventory " + standInInventoryID, named},
	} {
		t.Run(test.command, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInWork)},
				workByID:                   {ok(standInWork)},
				archiveByID:                {ok(standInArchive)},
				"GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/usage": {refused},
				"POST /api/v1/paths/query":                          {refused},
				workEntriesRoute:                                    {refused},
				refreshWork:                                         {refused},
			})
			runAgainst(t, server, strings.Fields(test.command)...).check(t, commandRun{stderr: test.sentence + clientListingSteps, exit: 1})
		})
	}
}
