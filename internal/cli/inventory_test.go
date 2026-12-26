// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The inventory commands are tested against a stand-in server that gives
// the contract's answers.

const (
	inventoriesRoute     = "GET /api/v1/inventories"
	emptyInventoryPage   = `{"items":[],"next_cursor":null,"total":0}`
	useInventoryRoute    = "PATCH /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0"
	inventoryReceipt     = `"inventory_use":{"location":"s3://example/listing?sig=PRIVATE","manifest_digest":"sha256:9b","published_at":"2026-11-19T14:00:00Z","put_in_use_at":"2026-11-20T14:00:00Z"}`
	commitInventoryRoute = "POST /api/v1/storage/work/inventories/commit"
	archiveByID          = "GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg"
)

// inventoryAge is the age a table prints for a time before today, whose
// digits change from day to day.
var inventoryAge = regexp.MustCompile(`\b[0-9]+d ago\b`)

// TestInventoryList checks the table, the tsv and the note of inventory
// list, and the query string of each page it asks for. The age in ENDED,
// the last column, is compared as "Nd ago".
func TestInventoryList(t *testing.T) {
	page := func(next string, items ...string) standInAnswer {
		return ok(`{"items": [` + strings.Join(items, ", ") + `], "next_cursor": ` + next + `, "total": 2}`)
	}
	onePrefix := strings.Replace(standInInUse, `"refreshable": true`, `"scope_prefix": "LAB/data", "refreshable": false`, 1)
	const tsvRunning = "inv_d6jf8q0fctc5g3p2m7k0\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\trunning\tserver\tfalse\t\\N\t\\N\t\\N\t\\N\t0001-01-01T00:00:00.000000000Z\t\\N\t\\N\t\\N\n"
	const tsvInUse = "inv_d6jf8q0fctc5g3p2m7k0\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\tcompleted\tserver\ttrue\t48210\t1318554959872\t2026-11-24T03:10:04.000000000Z\tfull\t2026-11-24T02:58:07.000000000Z\t/home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0\t0\t0\n"
	const noInventories = "note: no inventories\n  to request one: varve inventory create work\n  to import one: varve inventory import work LOCATION\n"

	for _, test := range []struct {
		name    string
		pages   []standInAnswer
		args    []string
		want    commandRun
		queries []string
	}{
		{
			name:  "every row shown",
			pages: []standInAnswer{page("null", standInRunning, standInInUse)},
			want: commandRun{stdout: "" +
				"ID                        STORAGE  PREFIX  STATUS     ORIGIN  IN-USE   FILES  ON DISK  ENDED\n" +
				"inv_d6jf8q0fctc5g3p2m7k0  work             running    server               —        —  \n" +
				"inv_d6jf8q0fctc5g3p2m7k0  work             completed  server  yes     48,210        —  Nd ago\n"},
			queries: []string{""},
		},
		{
			name:  "cut by --limit",
			pages: []standInAnswer{page(`"next"`, standInRunning)},
			args:  []string{"--limit", "1"},
			want: commandRun{
				stdout: "" +
					"ID                        STORAGE  PREFIX  STATUS   ORIGIN  IN-USE  FILES  ON DISK  ENDED\n" +
					"inv_d6jf8q0fctc5g3p2m7k0  work             running  server              —        —  \n",
				stderr: "note: 1 of 2 shown; --all for every row\n",
			},
			queries: []string{"limit=1"},
		},
		{
			name:    "--all follows the pages, asking for each --status",
			pages:   []standInAnswer{page(`"next"`, standInFailedWork), page("null", standInInUse)},
			args:    []string{"work", "--all", "--status", "failed", "--status", "completed"},
			queries: []string{"storage=work&status=failed&status=completed", "storage=work&status=failed&status=completed&cursor=next"},
			want: commandRun{stdout: "" +
				"ID                        STORAGE  PREFIX  STATUS     ORIGIN  IN-USE   FILES  ON DISK  ENDED\n" +
				"inv_d6jf8q0fctc5g3p2m7k0  work             failed     server               —        —  Nd ago\n" +
				"inv_d6jf8q0fctc5g3p2m7k0  work             completed  server  yes     48,210        —  Nd ago\n"},
		},
		{
			name:    "tsv of a storage and a status",
			pages:   []standInAnswer{page("null", standInRunning, standInInUse)},
			args:    []string{"work", "--status", "completed", "-o", "tsv"},
			want:    commandRun{stdout: inventoryListTSVHeader + tsvRunning + tsvInUse},
			queries: []string{"storage=work&status=completed"},
		},
		{
			name:    "tsv of an empty page is its header",
			pages:   []standInAnswer{ok(emptyInventoryPage)},
			args:    []string{"-o", "tsv"},
			want:    commandRun{stdout: inventoryListTSVHeader},
			queries: []string{""},
		},
		{
			name:  "tsv puts PREFIX after STORAGE",
			pages: []standInAnswer{page("null", onePrefix)},
			args:  []string{"-o", "tsv"},
			want: commandRun{stdout: inventoryListTSVHeader +
				"inv_d6jf8q0fctc5g3p2m7k0\tfs_d6jc2s8fctc5g3p2m7g0\tLAB/data\tcompleted\tserver\ttrue\t48210\t1318554959872\t2026-11-24T03:10:04.000000000Z\tfull\t2026-11-24T02:58:07.000000000Z\t/home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0\t0\t0\n"},
			queries: []string{""},
		},
		{
			name:    "none, as a table",
			pages:   []standInAnswer{ok(emptyInventoryPage)},
			args:    []string{"work"},
			want:    commandRun{stderr: noInventories},
			queries: []string{"storage=work"},
		},
		{
			name:    "none, wide",
			pages:   []standInAnswer{ok(emptyInventoryPage)},
			args:    []string{"work", "-o", "wide"},
			want:    commandRun{stderr: noInventories},
			queries: []string{"storage=work"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{inventoriesRoute: test.pages, workByID: {ok(standInWork)}})

			got := runAgainst(t, server, append([]string{"inventory", "list"}, test.args...)...)
			got.stdout = inventoryAge.ReplaceAllString(got.stdout, "Nd ago")
			got.check(t, test.want)
			if queries := stand.queries(inventoriesRoute); !slices.Equal(queries, test.queries) {
				t.Errorf("listInventories queries = %q, want %q", queries, test.queries)
			}
		})
	}
}

// TestInventoryShow checks what inventory show prints of the getInventory
// answers it is given, and its exit: 1 when --wait ends on a listing that
// failed or was not put in use.
func TestInventoryShow(t *testing.T) {
	onBucket := func(item string) string {
		return strings.Replace(item, `"fs_d6jc2s8fctc5g3p2m7g0"`, `"bk_d6jc2u0fctc5g3p2m7hg"`, 1)
	}
	// withFacts is standInInUse with the members given after its own and
	// the result members given before its coverage.
	withFacts := func(members, result string) string {
		item := strings.TrimSuffix(standInInUse, "}") + members + "}"
		return strings.Replace(item, `"coverage":`, result+`"coverage":`, 1)
	}
	// inUseLines are the lines of standInInUse, with access after Location
	// and facts after Listed.
	inUseLines := func(access, facts string) string {
		return "ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
			"Storage:      work\n" +
			"Origin:       server\n" +
			"Files kept:   in record\n" +
			"Refreshable:  yes\n" +
			"Status:       completed\n" +
			"In use:       yes\n" +
			"Location:     /home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0\n" +
			access +
			"Attempt:      1\n" +
			"Created:      2026-11-24 02:58 UTC\n" +
			"Ended:        2026-11-24 03:10 UTC\n" +
			"Coverage:     full\n" +
			"Files:        48,210\n" +
			"On disk:      —\n" +
			"Size:         1.2 TiB\n" +
			"Listed:       2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n" +
			facts
	}
	contractFields := withFacts(`,"anonymous":true,"stored_bytes":3145728,"scope_prefix":"atlas/runs","resumable":true,"resume_reason":"checkpoint_available","cancel_requested_at":"2026-11-24T03:10:00Z"`, `"artifact_state":"available",`)
	refusedUse := `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "origin": "server", "files_kept": "in_record", "refreshable": true, "status": "completed", "in_use": false, "attempt": 1, "created_at": "2026-12-22T00:03:07.057417239Z", "finished_at": "2026-12-22T00:03:07.057417239Z", "location": "/home/dana/.varveio/inventories/bk_d6jc2u0fctc5g3p2m7hg/inv_d6jf8q0fctc5g3p2m7k0", "result": {"allocated_bytes": null, "artifact_state": "available", "coverage": "full", "file_count": 1, "listing_finished_at": "2026-12-22T00:03:07.057417239Z", "listing_started_at": "2026-12-22T00:03:07.057417239Z", "size_bytes": 1, "unmeasured_entries": 0, "unsized_files": 0}, "error": null, ` +
		`"use_error": {"code": "INVENTORY_NOT_USABLE", "details": {"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "unreadable", "storage_id": "bk_d6jc2u0fctc5g3p2m7hg"}, "message": "the inventory could not be put in use", "request_id": null}}`
	const refusedUseLines = "" +
		"ID:                  inv_d6jf8q0fctc5g3p2m7k0\n" +
		"Storage:             archive\n" +
		"Origin:              server\n" +
		"Files kept:          in record\n" +
		"Refreshable:         yes\n" +
		"Status:              completed\n" +
		"In use:              no\n" +
		"Location:            /home/dana/.varveio/inventories/bk_d6jc2u0fctc5g3p2m7hg/inv_d6jf8q0fctc5g3p2m7k0\n" +
		"Attempt:             1\n" +
		"Created:             2026-12-22 00:03 UTC\n" +
		"Ended:               2026-12-22 00:03 UTC\n" +
		"Coverage:            full\n" +
		"Files:               1\n" +
		"Size:                1 B\n" +
		"Listed:              2026-12-22 00:03 UTC to 2026-12-22 00:03 UTC\n" +
		"Artifact:            available\n" +
		"Not in use because:  the inventory could not be put in use\n"
	// A listing of a Filesystem with a folder it could not read, as the
	// server answers it: one entry left out, which the count of files
	// does not miss, and the space on disk of what it read.
	unreadEntry := `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "server", "files_kept": "in_record", "refreshable": true, "status": "completed", "in_use": true, "attempt": 1, "created_at": "2026-12-22T00:03:04.080528000Z", "finished_at": "2026-12-22T00:03:04.296005000Z", "location": "/runs/a", "stored_bytes": 5362, "result": {"allocated_bytes": 12288, "artifact_state": "available", "coverage": "truncated", "file_count": 1, "listing_finished_at": "2026-12-22T00:03:04.188354000Z", "listing_started_at": "2026-12-22T00:03:04.152195000Z", "size_bytes": 5, "unmeasured_entries": 0, "unread_entries_only": 1, "unsized_files": 0}, "error": null, "use_error": null}`
	// An import of a filtered listing, which records no space on disk for
	// the root it lists.
	unmeasuredEntry := `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "imported", "files_kept": "in_place", "refreshable": false, "status": "completed", "in_use": false, "created_at": "2026-12-22T00:03:05.496118000Z", "finished_at": "2026-12-22T00:03:05.496118000Z", "location": "/runs/a", "result": {"allocated_bytes": 8192, "artifact_state": "available", "coverage": "truncated", "file_count": 1, "listing_finished_at": "2026-12-22T00:03:05.436475000Z", "listing_started_at": "2026-12-22T00:03:05.421443000Z", "size_bytes": 5, "unmeasured_entries": 1, "unsized_files": 0}, "error": null, "use_error": null}`

	for _, test := range []struct {
		name    string
		answers []standInAnswer
		storage string
		args    []string
		want    commandRun
		// json, when set, is the body -o json prints, indented.
		json string
	}{
		{name: "its lines", answers: []standInAnswer{ok(standInInUse)}, want: commandRun{stdout: inUseLines("", "")}},
		{
			name: "where an imported listing was",
			answers: []standInAnswer{ok(strings.Replace(standInInUse, `"origin": "server"`,
				`"origin": "imported", "imported_from": "/listings/work"`, 1))},
			want: commandRun{stdout: "" +
				"ID:             inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:        work\n" +
				"Origin:         imported\n" +
				"Files kept:     in record\n" +
				"Imported from:  /listings/work\n" +
				"Refreshable:    yes\n" +
				"Status:         completed\n" +
				"In use:         yes\n" +
				"Location:       /home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Attempt:        1\n" +
				"Created:        2026-11-24 02:58 UTC\n" +
				"Ended:          2026-11-24 03:10 UTC\n" +
				"Coverage:       full\n" +
				"Files:          48,210\n" +
				"On disk:        —\n" +
				"Size:           1.2 TiB\n" +
				"Listed:         2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n"},
		},
		{
			name:    "the progress of a running listing",
			answers: []standInAnswer{ok(strings.Replace(standInRunning, `"progress": null`, `"progress": {"entry_count": 1503, "size_bytes": 2048}`, 1))},
			want: commandRun{stdout: "" +
				"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:      work\n" +
				"Origin:       server\n" +
				"Files kept:   in record\n" +
				"Refreshable:  no\n" +
				"Status:       running\n" +
				"In use:       no\n" +
				"Created:      0001-01-01 00:00 UTC\n" +
				"Progress:     1,503 entries, — on disk\n"},
		},
		{
			name:    "--wait on a listing that failed",
			answers: []standInAnswer{ok(standInRunning), ok(standInFailedWork)},
			args:    []string{"--wait"},
			want: commandRun{
				stdout: "" +
					"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:      work\n" +
					"Origin:       server\n" +
					"Files kept:   in record\n" +
					"Refreshable:  no\n" +
					"Status:       failed\n" +
					"In use:       no\n" +
					"Created:      2026-11-24 02:58 UTC\n" +
					"Ended:        2026-11-24 03:00 UTC\n" +
					"Error:        the disk went away\n",
				exit: 1,
			},
		},
		{
			name:    "--wait: completed and not put in use, -o json",
			answers: []standInAnswer{ok(standInRunning), ok(standInNotUsed)},
			args:    []string{"--wait", "-o", "json"},
			json:    standInNotUsed,
			want:    commandRun{exit: 1},
		},
		{
			name:    "not put in use",
			answers: []standInAnswer{ok(refusedUse)},
			storage: archiveByID,
			want:    commandRun{stdout: refusedUseLines},
		},
		{
			name:    "--wait: not put in use exits 1",
			answers: []standInAnswer{ok(refusedUse)},
			storage: archiveByID,
			args:    []string{"--wait"},
			want:    commandRun{stdout: refusedUseLines, exit: 1},
		},
		{
			name:    "not found",
			answers: []standInAnswer{refusal(404, "INVENTORY_NOT_FOUND", `{"inventory": "inv_d6jf8q0fctc5g3p2m7k0"}`)},
			want:    commandRun{stderr: "error: no inventory has the ID inv_d6jf8q0fctc5g3p2m7k0\n  to see what is recorded: varve inventory list\n", exit: 1},
		},
		{
			name:    "the contract's fields, of a Bucket",
			answers: []standInAnswer{ok(strings.Replace(onBucket(contractFields), `"refreshable": true`, `"refreshable": false`, 1))},
			storage: archiveByID,
			want: commandRun{stdout: "" +
				"ID:              inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:         archive\n" +
				"Prefix:          archive:atlas/runs\n" +
				"Origin:          server\n" +
				"Files kept:      in record\n" +
				"Refreshable:     no\n" +
				"Status:          completed\n" +
				"In use:          yes\n" +
				"Location:        /home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Access:          anonymous\n" +
				"Attempt:         1\n" +
				"Created:         2026-11-24 02:58 UTC\n" +
				"Ended:           2026-11-24 03:10 UTC\n" +
				"Stop requested:  2026-11-24 03:10 UTC\n" +
				"Coverage:        full\n" +
				"Files:           48,210\n" +
				"Size:            1.2 TiB\n" +
				"Listed:          2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n" +
				"Artifact:        available\n" +
				"Resume:          checkpoint_available\n" +
				"Stored:          3.0 MiB\n"},
		},
		{
			name:    "the contract's fields, -o json",
			answers: []standInAnswer{ok(onBucket(contractFields))},
			storage: archiveByID,
			args:    []string{"-o", "json"},
			json:    onBucket(contractFields),
		},
		{
			name:    "facts recorded",
			answers: []standInAnswer{ok(withFacts(`,"anonymous":true,"stored_bytes":3145728,"resumable":true,"resume_reason":"checkpoint_available"`, `"artifact_state":"available",`))},
			want:    commandRun{stdout: inUseLines("Access:       anonymous\n", "Artifact:     available\nResume:       checkpoint_available\nStored:       3.0 MiB\n")},
		},
		{
			name:    "facts null",
			answers: []standInAnswer{ok(withFacts(`,"anonymous":null,"stored_bytes":null,"resume_reason":null,"cancel_requested_at":null`, `"artifact_state":null,`))},
			want:    commandRun{stdout: inUseLines("", "")},
		},
		{
			name:    "measured zero and credentialed access",
			answers: []standInAnswer{ok(withFacts(`,"anonymous":false,"stored_bytes":0`, ""))},
			want:    commandRun{stdout: inUseLines("", "Stored:       0 B\n")},
		},
		{
			name:    "a stop requested is dated after Ended",
			answers: []standInAnswer{ok(withFacts(`,"cancel_requested_at":"2026-11-24T03:09:45Z"`, ""))},
			want: commandRun{stdout: "" +
				"ID:              inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:         work\n" +
				"Origin:          server\n" +
				"Files kept:      in record\n" +
				"Refreshable:     yes\n" +
				"Status:          completed\n" +
				"In use:          yes\n" +
				"Location:        /home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Attempt:         1\n" +
				"Created:         2026-11-24 02:58 UTC\n" +
				"Ended:           2026-11-24 03:10 UTC\n" +
				"Stop requested:  2026-11-24 03:09 UTC\n" +
				"Coverage:        full\n" +
				"Files:           48,210\n" +
				"On disk:         —\n" +
				"Size:            1.2 TiB\n" +
				"Listed:          2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n"},
		},
		{
			name:    "lengths not summed: the size unknown and no note",
			answers: []standInAnswer{ok(onBucket(strings.Replace(standInInUse, `"size_bytes": 1318554959872, "allocated_bytes": null, "unsized_files": 0,`, `"size_bytes": null, "allocated_bytes": null, "unsized_files": null,`, 1)))},
			storage: archiveByID,
			want: commandRun{stdout: "" +
				"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:      archive\n" +
				"Origin:       server\n" +
				"Files kept:   in record\n" +
				"Refreshable:  yes\n" +
				"Status:       completed\n" +
				"In use:       yes\n" +
				"Location:     /home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Attempt:      1\n" +
				"Created:      2026-11-24 02:58 UTC\n" +
				"Ended:        2026-11-24 03:10 UTC\n" +
				"Coverage:     full\n" +
				"Files:        48,210\n" +
				"Size:         —\n" +
				"Listed:       2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n"},
		},
		{
			name:    "a lower bound: Size bare beside Files, and unknown",
			answers: []standInAnswer{ok(strings.Replace(standInNotUsed, `"size_bytes": 4096`, `"size_bytes": null`, 1))},
			want: commandRun{stdout: "" +
				"ID:                  inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:             work\n" +
				"Origin:              server\n" +
				"Files kept:          in record\n" +
				"Refreshable:         yes\n" +
				"Status:              completed\n" +
				"In use:              no\n" +
				"Created:             0001-01-01 00:00 UTC\n" +
				"Coverage:            truncated\n" +
				"Files:               at least 310\n" +
				"On disk:             —\n" +
				"Size:                —\n" +
				"Listed:              2026-11-20 14:00 UTC to 2026-11-20 15:00 UTC\n" +
				"Not in use because:  another inventory was put in use first\n"},
		},
		{
			name:    "an entry it could not read",
			answers: []standInAnswer{ok(unreadEntry)},
			want: commandRun{
				stdout: "" +
					"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:      work\n" +
					"Origin:       server\n" +
					"Files kept:   in record\n" +
					"Refreshable:  yes\n" +
					"Status:       completed\n" +
					"In use:       yes\n" +
					"Location:     /runs/a\n" +
					"Attempt:      1\n" +
					"Created:      2026-12-22 00:03 UTC\n" +
					"Ended:        2026-12-22 00:03 UTC\n" +
					"Coverage:     truncated\n" +
					"Files:        1\n" +
					"On disk:      12.0 KiB\n" +
					"Size:         5 B\n" +
					"Listed:       2026-12-22 00:03 UTC to 2026-12-22 00:03 UTC\n" +
					"Artifact:     available\n" +
					"Stored:       5.2 KiB\n",
				stderr: "note: 1 entry could not be read\n",
			},
		},
		{
			name:    "an entry with no recorded space on disk",
			answers: []standInAnswer{ok(unmeasuredEntry)},
			want: commandRun{
				stdout: "" +
					"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:      work\n" +
					"Origin:       imported\n" +
					"Files kept:   in place\n" +
					"Refreshable:  no\n" +
					"Status:       completed\n" +
					"In use:       no\n" +
					"Location:     /runs/a\n" +
					"Created:      2026-12-22 00:03 UTC\n" +
					"Ended:        2026-12-22 00:03 UTC\n" +
					"Coverage:     truncated\n" +
					"Files:        at least 1\n" +
					"On disk:      8.0 KiB\n" +
					"Size:         5 B\n" +
					"Listed:       2026-12-22 00:03 UTC to 2026-12-22 00:03 UTC\n" +
					"Artifact:     available\n",
				stderr: "note: 1 entry under work: has no recorded space on disk and is not in On disk\n",
			},
		},
		{
			name:    "the reason of an interruption before Resume",
			answers: []standInAnswer{ok(`{"id":"` + standInInventoryID + `","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","origin":"server","files_kept":"in_record","refreshable":false,"status":"interrupted","in_use":false,"location":"/runs/a","attempt":1,"created_at":"2026-11-24T02:58:07Z","finished_at":"2026-11-24T03:10:04Z","interruption_reason":"process_lost","resume_reason":"checkpoint_available","resumable":true}`)},
			want: commandRun{stdout: "" +
				"ID:                   inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:              work\n" +
				"Origin:               server\n" +
				"Files kept:           in record\n" +
				"Refreshable:          no\n" +
				"Status:               interrupted\n" +
				"In use:               no\n" +
				"Location:             /runs/a\n" +
				"Attempt:              1\n" +
				"Created:              2026-11-24 02:58 UTC\n" +
				"Ended:                2026-11-24 03:10 UTC\n" +
				"Interrupted because:  process_lost\n" +
				"Resume:               checkpoint_available\n"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			storage := workByID
			answer := ok(standInWork)
			if test.storage != "" {
				storage, answer = test.storage, ok(standInArchive)
			}
			server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: test.answers, storage: {answer}})

			got := runAgainst(t, server, append([]string{"inventory", "show", standInInventoryID}, test.args...)...)
			if test.json != "" {
				var want bytes.Buffer
				if err := json.Indent(&want, []byte(test.json), "", "  "); err != nil {
					t.Fatal(err)
				}
				test.want.stdout = want.String() + "\n"
			}
			got.check(t, test.want)
		})
	}
}

// TestInventoryOperand checks that only a canonical inventory ID is sent:
// a letter past v, or a last character other than 0 or g, names no
// inventory and is refused before any request. An ID in uppercase, wholly
// or in part, is sent in its canonical lowercase spelling.
func TestInventoryOperand(t *testing.T) {
	const deleteRoute = "DELETE /api/v1/inventories/" + standInInventoryID
	for _, word := range []string{"inv_D6JF8Q0FCTC5G3P2M7K0", "INV_D6JF8Q0FCTC5G3P2M7K0", "Inv_d6jf8q0fctc5g3p2m7k0"} {
		t.Run(word, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{deleteRoute: {ok(standInNotUsed)}, workByID: {ok(standInWork)}})
			runAgainst(t, server, "inventory", "remove", word).check(t, commandRun{stdout: "Removed inventory inv_d6jf8q0fctc5g3p2m7k0 of work\n"})
			sameWrites(t, stand, deleteRoute)
		})
	}

	for _, refused := range []struct{ command, word string }{
		{"remove", "inv_zzzzzzzzzzzzzzzzzzzz"},
		{"remove", "inv_d6jf8q0fctc5g3p2m7k1"},
		{"remove", "ca_d6jf8q0fctc5g3p2m7k0"},
		{"remove", "inv_d6jf8q0fctc5g3p2m7k"},
		{"remove", "İnv_d6jf8q0fctc5g3p2m7k0"},
		{"show", "work"},
	} {
		t.Run(refused.command+" "+refused.word, func(t *testing.T) {
			server, stand := serveRoutes(t, nil)
			runAgainst(t, server, "inventory", refused.command, refused.word).check(t, commandRun{
				stderr: "error: \"" + refused.word + "\" is not an INVENTORY (inv_…)\n  see: varve inventory " + refused.command + " --help\n",
				exit:   2,
			})
			if sent := sentRequests(stand); len(sent) != 0 {
				t.Errorf("sent %q, want no request", sent)
			}
		})
	}
}
