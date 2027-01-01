// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

func started(inventory string) string {
	return `{"created": true, "inventory": ` + inventory + `}`
}

func changedInventory(inventory string, changed bool) string {
	return fmt.Sprintf(`{"inventory":%s,"changed":%t}`, inventory, changed)
}

// unreadListing is the listing of a Filesystem with a folder it could not
// read, as the server answers it once it ends: one entry left out, which
// the count of files does not miss, and the space on disk of what it read.
const unreadListing = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "server", "files_kept": "in_record", "refreshable": true, "status": "completed", "in_use": true, "attempt": 1, "result": {"allocated_bytes": 12288, "coverage": "truncated", "file_count": 1, "size_bytes": 5, "unmeasured_entries": 0, "unread_entries_only": 1, "unsized_files": 0}, "error": null, "use_error": null}`

// retentionNote is the note of inventory create on work, whose retention
// is two.
const retentionNote = "note: work keeps this listing and the one it replaced, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve storage edit work --inventory-retention all\n"

// TestInventoryCreate checks the createInventory inventory create sends,
// the line it prints of the listing it waited for, the note of the
// storage's retention, and its exit.
func TestInventoryCreate(t *testing.T) {
	const createRoute = "POST /api/v1/storage/work/inventories"
	const inUseLine = "inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, — on disk), in use\n"
	const interruptedWork = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "server", "status": "interrupted", "interruption_reason": "network", "resumable": true, "result": null, "error": null, "use_error": null}`

	for _, test := range []struct {
		name string
		// started is the inventory createInventory answers, end what
		// getInventory answers, and storage the answers of getStorage.
		started, end string
		storage      []standInAnswer
		args         []string
		// held holds the second getStorage, which reads the retention,
		// until the request ends.
		held   bool
		want   commandRun
		json   string
		writes []string
		// asked is the count of getInventory requests.
		asked int
	}{
		{
			name: "waited for and put in use", end: standInInUse,
			want:  commandRun{stdout: inUseLine, stderr: retentionNote},
			asked: 1,
		},
		{
			name: "retention and slug changed during the wait", end: standInInUse,
			storage: []standInAnswer{ok(standInWork), ok(strings.NewReplacer(`"two"`, `"latest"`, `"work"`, `"sample"`).Replace(standInWork))},
			args:    []string{"--endpoint", "@ENDPOINT@"},
			want: commandRun{
				stdout: inUseLine,
				stderr: "note: sample keeps only this listing, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve --endpoint @ENDPOINT@ storage edit sample --inventory-retention all\n",
			},
			asked: 1,
		},
		{
			name: "no retention note once its read times out", end: standInInUse,
			held:  true,
			want:  commandRun{stdout: inUseLine},
			asked: 1,
		},
		{
			name: "no retention note for all", end: standInInUse,
			storage: []standInAnswer{ok(strings.Replace(standInWork, `"two"`, `"all"`, 1))},
			want:    commandRun{stdout: inUseLine},
			asked:   1,
		},
		{
			name:    "no retention note for an imported listing",
			started: strings.Replace(standInInUse, `"server"`, `"imported"`, 1), end: strings.Replace(standInInUse, `"server"`, `"imported"`, 1),
			want:  commandRun{stdout: inUseLine},
			asked: 0,
		},
		{
			name:    "no retention note for a listing of a prefix",
			started: strings.Replace(standInInUse, `"in_use"`, `"scope_prefix":"runs/", "in_use"`, 1), end: strings.Replace(standInInUse, `"in_use"`, `"scope_prefix":"runs/", "in_use"`, 1),
			want:  commandRun{stdout: inUseLine},
			asked: 0,
		},
		{
			name: "a listing that failed", end: standInFailedWork,
			want:  commandRun{stdout: "inv_d6jf8q0fctc5g3p2m7k0 failed\n", stderr: "error: the listing of work failed: the disk went away\n", exit: 1},
			asked: 1,
		},
		{
			name: "a listing without the setting it needs", end: strings.Replace(standInFailedWork, `"the disk went away", "details": {}`, `"SETTING is not set", "details": {"reason": "configuration", "setting": "SETTING"}`, 1),
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 failed\n",
				stderr: "error: the listing of work failed: SETTING is not set\n  to see what it takes: varve help environment\n",
				exit:   1,
			},
			asked: 1,
		},
		{
			name: "a listing that was interrupted", end: interruptedWork,
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 interrupted\n",
				stderr: "error: the listing of work was interrupted: it could not reach the storage over the network\n  to carry it on: varve inventory resume inv_d6jf8q0fctc5g3p2m7k0\n",
				exit:   1,
			},
			asked: 1,
		},
		{
			name: "an HDFS listing that reached no NameNode", end: interruptedWork, storage: []standInAnswer{ok(remoteStorage)},
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 interrupted\n",
				stderr: "error: the listing of hd was interrupted: it could not reach a NameNode that VARVE_HDFS_NAMENODES names\n" +
					"  to carry it on once that NameNode answers: varve inventory resume inv_d6jf8q0fctc5g3p2m7k0\n" +
					"  to list it again after changing the setting: varve inventory create hd\n",
				exit: 1,
			},
			asked: 1,
		},
		{
			name: "completed and not put in use", end: standInNotUsed,
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (at least 310 files, — on disk)\n",
				stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 was not put in use: another inventory was put in use first\n",
				exit:   1,
			},
			asked: 1,
		},
		{
			name: "an entry it could not read", end: unreadListing,
			want:  commandRun{stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (1 file, 12.0 KiB on disk), in use\n", stderr: "note: 1 entry could not be read\n" + retentionNote},
			asked: 1,
		},
		{
			name: "--no-wait --anonymous", end: standInInUse,
			args:   []string{"--anonymous", "--no-wait"},
			want:   commandRun{stdout: "inv_d6jf8q0fctc5g3p2m7k0 running\n"},
			writes: []string{createRoute + ` {"anonymous":true}`},
		},
		{
			name: "-o json, waited for", end: standInFailedWork,
			args:  []string{"-o", "json"},
			json:  started(standInFailedWork),
			want:  commandRun{exit: 1},
			asked: 1,
		},
		{
			name:   "an unknown flag",
			args:   []string{"--prefix", "data"},
			want:   commandRun{stderr: "error: unknown flag --prefix\n  see: varve inventory create --help\n", exit: 2},
			writes: []string{},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.started == "" {
				test.started = standInRunning
			}
			if test.storage == nil {
				test.storage = []standInAnswer{ok(standInWork)}
			}
			if test.writes == nil {
				test.writes = []string{createRoute + " {}"}
			}
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				createRoute:    {{201, started(test.started)}},
				inventoryRoute: {ok(test.end)},
				workByID:       test.storage,
			})
			args := append([]string{"inventory", "create", "work"}, test.args...)
			for i := range args {
				args[i] = strings.ReplaceAll(args[i], "@ENDPOINT@", server.URL)
			}
			var got commandRun
			if test.held {
				// Run on a synctest bubble's clock so the 2s retention
				// timeout fires without waiting in real time. Released
				// after streamDeadline, the read would answer and print
				// the note.
				t.Setenv("VARVE_ENDPOINT", "")
				var waited time.Duration
				synctest.Test(t, func(t *testing.T) {
					began := time.Now()
					release := make(chan struct{})
					guard := time.AfterFunc(streamDeadline, func() { close(release) })
					defer guard.Stop()
					connect := connectHandler(t, holdRoute(server.Config.Handler, workByID, 1, release))
					got = runConnected(t, "", connect, connect, args...)
					waited = time.Since(began)
				})
				// The one poll of getInventory waits 100ms first; the
				// retention read then waits its two-second deadline
				// (api/v1/spec/cli/commands/inventory-create.md).
				if want := 2100 * time.Millisecond; waited != want {
					t.Errorf("retention timeout waited %s, want %s", waited, want)
				}
			} else {
				got = runAgainst(t, server, args...)
			}
			if test.json != "" {
				if !sameJSON(t, got.stdout, test.json) {
					t.Errorf("stdout = %s, want %s", got.stdout, test.json)
				}
				got.stdout = ""
			}
			test.want.stderr = strings.ReplaceAll(test.want.stderr, "@ENDPOINT@", server.URL)
			got.check(t, test.want)
			sameWrites(t, stand, test.writes...)
			if asked := stand.queries(inventoryRoute); len(asked) != test.asked {
				t.Errorf("getInventory was asked %d times, want %d", len(asked), test.asked)
			}
		})
	}
}

// TestInventoryImport checks the commitInventory that inventory import sends
// for an address, its receipt, and its exit. That is 1 when the import was to
// be put in use and is not.
func TestInventoryImport(t *testing.T) {
	external := strings.Replace(standInExternal, `"result": {`, `"created_at": "2026-11-19T14:00:00Z", "result": {"listing_started_at": "2026-11-19T12:00:00Z", "listing_finished_at": "2026-11-19T13:00:00Z",`, 1)
	const externalReceipt = "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk)\n" +
		"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
		"Storage:      work\n" +
		"Origin:       imported\n" +
		"Files kept:   in place\n" +
		"Refreshable:  no\n" +
		"Status:       completed\n" +
		"In use:       no\n" +
		"Location:     s3://example-inventories/work/\n" +
		"Created:      2026-11-19 14:00 UTC\n" +
		"Coverage:     full\n" +
		"Files:        3\n" +
		"On disk:      —\n" +
		"Size:         12 B\n" +
		"Listed:       2026-11-19 12:00 UTC to 2026-11-19 13:00 UTC\n"
	detailed := strings.Replace(standInExternal, `"coverage":`, `"artifact_state":"available","listing_started_at":"2026-11-19T13:00:00Z","listing_finished_at":"2026-11-19T13:50:00Z","coverage":`, 1)
	detailed = strings.TrimSuffix(detailed, "}") + `,"created_at":"2026-11-19T14:00:00Z","finished_at":"2026-11-19T14:00:00Z","stored_bytes":3145728}`
	ofLab := strings.Replace(standInExternal, `"result": {"coverage": "full", "file_count": 3, "size_bytes": 12}`,
		`"scope_prefix": "lab", "result": {"artifact_state":"available","listing_started_at":"2026-11-19T13:00:00Z","listing_finished_at":"2026-11-19T13:50:00Z","coverage": "full", "file_count": 3, "size_bytes": 12, "allocated_bytes": 24576, "unsized_files": 0, "unmeasured_entries": 1}`, 1)
	ofLab = strings.TrimSuffix(ofLab, "}") + `,"created_at":"2026-11-19T14:00:00Z","finished_at":"2026-11-19T14:00:00Z"}`
	notUsed := strings.Replace(standInNotUsed, `"origin": "server", "files_kept": "in_record", "refreshable": true`, `"origin": "imported", "files_kept": "in_place", "refreshable": false`, 1)
	notUsed = strings.Replace(notUsed, `"result": {`, `"created_at": "2026-11-20T16:00:00Z", "result": {`, 1)
	clientListing := strings.Replace(external, `"use_error": null`, `"use_error": {"code": "INVENTORY_NOT_USABLE", "details": {"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "unreadable", "cause": "client_reader", "bucket_storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0"}, "message": "the inventory could not be put in use", "request_id": null}`, 1)
	notOneFilesystem := strings.Replace(external, `"use_error": null`, `"use_error": {"code": "INVENTORY_NOT_USABLE", "details": {"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "not_one_filesystem", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0"}, "message": "the inventory could not be put in use", "request_id": null}`, 1)
	// again is the answer to a repeat of the import of external, with edit replaced
	// in it.
	again := func(edit ...string) standInAnswer {
		edit = append(edit, `"created": true`, `"created": false`, `"coverage":`, `"current_through": "2026-11-19T13:00:00Z", "coverage":`)
		return ok(strings.NewReplacer(edit...).Replace(started(external)))
	}
	const anotherInUse = "inv_d6jd41gfctc5g3p2m7j0"
	for _, test := range []struct {
		name   string
		args   []string
		answer standInAnswer
		// inUse is what anotherInUse, the inventory that work has in use, is
		// current through. Without it work has no other in use.
		inUse string
		sent  string
		want  commandRun
		json  string
	}{
		{
			name:   "with --no-use and --expected-digest",
			args:   []string{"s3://example-inventories/work", "--no-use", "--expected-digest", "sha256:9b"},
			answer: standInAnswer{201, started(external)},
			sent:   `{"location":"s3://example-inventories/work","manifest_digest":"sha256:9b","use":false}`,
			want:   commandRun{stdout: externalReceipt},
		},
		{
			name:   "an az:// prefix is sent as typed",
			args:   []string{"az://acct/listings/"},
			answer: standInAnswer{201, started(strings.Replace(external, `"in_use": false`, `"in_use": true`, 1))},
			sent:   `{"location":"az://acct/listings/"}`,
			want:   commandRun{stdout: strings.NewReplacer(" completed (3 files, — on disk)", " completed (3 files, — on disk), in use", "In use:       no", "In use:       yes").Replace(externalReceipt)},
		},
		{
			name:   "another refusal of the location is the server's",
			args:   []string{"az://acct/listings/"},
			answer: refusal(400, "INVALID_REQUEST", `{"field": "location"}`),
			sent:   `{"location":"az://acct/listings/"}`,
			want:   commandRun{stderr: "error: the server's own words\n", exit: 1},
		},
		{
			name:   "an address the server may not read",
			args:   []string{"s3://example-inventories/work/"},
			answer: refusal(400, "INVALID_REQUEST", `{"field": "location", "reason": "location_not_allowed"}`),
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{stderr: "error: this server does not read listings at s3://example-inventories/work/\n" +
				"  to let it read there: start the server with varve serve --allow-import-from s3://example-inventories/work/\n" +
				"  to import a copy: download the listing and give its folder\n", exit: 1},
		},
		{
			name:   "an address inside a Bucket only the client reads",
			args:   []string{"s3://example-archive/listing/"},
			answer: refusal(400, "INVALID_REQUEST", `{"field": "location", "reason": "client_reader", "storage_id": "bk_d6jc2u0fctc5g3p2m7hg"}`),
			sent:   `{"location":"s3://example-archive/listing/"}`,
			want: commandRun{stderr: "error: s3://example-archive/listing/ is in archive, which only the client reads\n" +
				"  to import a copy: download the listing and give its folder\n", exit: 1},
		},
		{
			name:   "an address whose store refuses the server",
			args:   []string{"s3://example-inventories/work/"},
			answer: refusal(400, "INVALID_INVENTORY", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "location": "s3://example-inventories/work/", "reason": "location_unreadable"}`),
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{stderr: "error: the server's own words\n" +
				"  to let the server read it: give the server's account read access to s3://example-inventories/work/\n", exit: 1},
		},
		{
			name:   "a listing of versions",
			args:   []string{"s3://example-inventories/work/"},
			answer: refusal(400, "INVALID_INVENTORY", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "location": "s3://example-inventories/work/", "reason": "versions_unsupported"}`),
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want:   commandRun{stderr: "error: the server's own words\n  to import it: list the bucket again without --all-versions\n", exit: 1},
		},
		{
			name:   "not put in use: a listing only the client reads",
			args:   []string{"s3://example-inventories/work/"},
			answer: standInAnswer{201, started(clientListing)},
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk)\n" +
					"ID:                  inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:             work\n" +
					"Origin:              imported\n" +
					"Files kept:          in place\n" +
					"Refreshable:         no\n" +
					"Status:              completed\n" +
					"In use:              no\n" +
					"Location:            s3://example-inventories/work/\n" +
					"Created:             2026-11-19 14:00 UTC\n" +
					"Coverage:            full\n" +
					"Files:               3\n" +
					"On disk:             —\n" +
					"Size:                12 B\n" +
					"Listed:              2026-11-19 12:00 UTC to 2026-11-19 13:00 UTC\n" +
					"Not in use because:  the inventory could not be put in use\n",
				stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 was not put in use: the inventory could not be put in use\n" +
					"  to let the server read it: varve storage edit archive --reader server\n" +
					"  to import a copy: download the listing, then varve inventory import work FOLDER\n" +
					"  to use another inventory: varve inventory list work\n",
				exit: 1,
			},
		},
		{
			name:   "the receipt's every line",
			args:   []string{"s3://example-inventories/work/", "--no-use"},
			answer: standInAnswer{201, started(detailed)},
			sent:   `{"location":"s3://example-inventories/work/","use":false}`,
			want: commandRun{stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk)\n" +
				"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:      work\n" +
				"Origin:       imported\n" +
				"Files kept:   in place\n" +
				"Refreshable:  no\n" +
				"Status:       completed\n" +
				"In use:       no\n" +
				"Location:     s3://example-inventories/work/\n" +
				"Created:      2026-11-19 14:00 UTC\n" +
				"Ended:        2026-11-19 14:00 UTC\n" +
				"Coverage:     full\n" +
				"Files:        3\n" +
				"On disk:      —\n" +
				"Size:         12 B\n" +
				"Listed:       2026-11-19 13:00 UTC to 2026-11-19 13:50 UTC\n"},
		},
		{
			name:   "a listing of a folder notes what On disk leaves out",
			args:   []string{"s3://example-inventories/work/", "--no-use"},
			answer: standInAnswer{201, started(ofLab)},
			sent:   `{"location":"s3://example-inventories/work/","use":false}`,
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, 24.0 KiB on disk), of work:lab\n" +
					"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:      work\n" +
					"Prefix:       work:lab\n" +
					"Origin:       imported\n" +
					"Files kept:   in place\n" +
					"Refreshable:  no\n" +
					"Status:       completed\n" +
					"In use:       no\n" +
					"Location:     s3://example-inventories/work/\n" +
					"Created:      2026-11-19 14:00 UTC\n" +
					"Ended:        2026-11-19 14:00 UTC\n" +
					"Coverage:     full\n" +
					"Files:        3\n" +
					"On disk:      24.0 KiB\n" +
					"Size:         12 B\n" +
					"Listed:       2026-11-19 13:00 UTC to 2026-11-19 13:50 UTC\n",
				stderr: "note: 1 entry under work:lab has no recorded space on disk and is not in On disk\n",
			},
		},
		{
			name:   "a scoped import beside a listing of the whole storage",
			args:   []string{"s3://example-inventories/work/"},
			answer: standInAnswer{201, started(strings.Replace(external, `"in_use": false`, `"in_use": false, "scope_prefix": "lab"`, 1))},
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk), of work:lab\n" +
					"ID:           inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:      work\n" +
					"Prefix:       work:lab\n" +
					"Origin:       imported\n" +
					"Files kept:   in place\n" +
					"Refreshable:  no\n" +
					"Status:       completed\n" +
					"In use:       no\n" +
					"Location:     s3://example-inventories/work/\n" +
					"Created:      2026-11-19 14:00 UTC\n" +
					"Coverage:     full\n" +
					"Files:        3\n" +
					"On disk:      —\n" +
					"Size:         12 B\n" +
					"Listed:       2026-11-19 12:00 UTC to 2026-11-19 13:00 UTC\n",
				stderr: "note: inv_d6jf8q0fctc5g3p2m7k0 was not put in use: work has a listing of the whole storage in use\n" +
					"  to browse it: varve inventory use inv_d6jf8q0fctc5g3p2m7k0\n",
			},
		},
		{
			name:   "an import older than the listing in use",
			args:   []string{"s3://example-inventories/work/"},
			answer: standInAnswer{201, started(external)},
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{
				stdout: externalReceipt,
				stderr: "note: inv_d6jf8q0fctc5g3p2m7k0 was not put in use: work has a newer listing in use\n" +
					"  to browse it: varve inventory use inv_d6jf8q0fctc5g3p2m7k0\n",
			},
		},
		{
			name:   "imported again, in use",
			args:   []string{"s3://example-inventories/work/", "--no-use"},
			answer: again(`"in_use": false`, `"in_use": true`),
			sent:   `{"location":"s3://example-inventories/work/","use":false}`,
			want: commandRun{
				stdout: strings.NewReplacer(" on disk)", " on disk), in use", "In use:       no", "In use:       yes").Replace(externalReceipt),
				stderr: "note: inv_d6jf8q0fctc5g3p2m7k0 is already imported and in use; nothing changed\n",
			},
		},
		{
			name:   "imported again, nothing in use",
			args:   []string{"s3://example-inventories/work/"},
			answer: again(),
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{
				stdout: externalReceipt,
				stderr: "note: inv_d6jf8q0fctc5g3p2m7k0 is already imported but not in use; nothing changed\n" +
					"  to browse it: varve inventory use inv_d6jf8q0fctc5g3p2m7k0\n",
			},
		},
		{
			name:   "a listing of a folder imported again, nothing in use",
			args:   []string{"s3://example-inventories/work/"},
			answer: again(`"in_use": false`, `"in_use": false, "scope_prefix": "lab"`),
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{
				stdout: strings.NewReplacer(" on disk)", " on disk), of work:lab", "Origin:", "Prefix:       work:lab\nOrigin:").Replace(externalReceipt),
				stderr: "note: inv_d6jf8q0fctc5g3p2m7k0 is already imported but not in use; nothing changed\n" +
					"  to browse it: varve inventory use inv_d6jf8q0fctc5g3p2m7k0\n",
			},
		},
		{
			name:   "imported again, an older listing in use",
			args:   []string{"s3://example-inventories/work/"},
			answer: again(),
			inUse:  "2026-11-19T12:59:59Z",
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{
				stdout: externalReceipt,
				stderr: "note: inv_d6jf8q0fctc5g3p2m7k0 is already imported but not in use; nothing changed\n" +
					"  to browse it: varve inventory use inv_d6jf8q0fctc5g3p2m7k0\n",
			},
		},
		{
			name:   "imported again, a newer listing in use",
			args:   []string{"s3://example-inventories/work/"},
			answer: again(),
			inUse:  "2026-11-19T13:00:01Z",
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{
				stdout: externalReceipt,
				stderr: "note: inv_d6jf8q0fctc5g3p2m7k0 is already imported but not in use: work has a newer listing in use; nothing changed\n" +
					"  to browse it: varve inventory use inv_d6jf8q0fctc5g3p2m7k0\n",
			},
		},
		{
			name:   "not put in use although asked",
			args:   []string{"s3://example-inventories/work/"},
			answer: standInAnswer{201, started(notUsed)},
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (at least 310 files, — on disk)\n" +
					"ID:                  inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:             work\n" +
					"Origin:              imported\n" +
					"Files kept:          in place\n" +
					"Refreshable:         no\n" +
					"Status:              completed\n" +
					"In use:              no\n" +
					"Created:             2026-11-20 16:00 UTC\n" +
					"Coverage:            truncated\n" +
					"Files:               at least 310\n" +
					"On disk:             —\n" +
					"Size:                4.0 KiB\n" +
					"Listed:              2026-11-20 14:00 UTC to 2026-11-20 15:00 UTC\n" +
					"Not in use because:  another inventory was put in use first\n",
				stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 was not put in use: another inventory was put in use first\n",
				exit:   1,
			},
		},
		{
			name:   "not put in use although asked, -o json",
			args:   []string{"s3://example-inventories/work/", "-o", "json"},
			answer: standInAnswer{201, started(notUsed)},
			sent:   `{"location":"s3://example-inventories/work/"}`,
			json:   started(notUsed),
			want:   commandRun{exit: 1},
		},
		{
			name:   "not put in use: a listing not kept to one filesystem",
			args:   []string{"s3://example-inventories/work/"},
			answer: standInAnswer{201, started(notOneFilesystem)},
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk)\n" +
					"ID:                  inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:             work\n" +
					"Origin:              imported\n" +
					"Files kept:          in place\n" +
					"Refreshable:         no\n" +
					"Status:              completed\n" +
					"In use:              no\n" +
					"Location:            s3://example-inventories/work/\n" +
					"Created:             2026-11-19 14:00 UTC\n" +
					"Coverage:            full\n" +
					"Files:               3\n" +
					"On disk:             —\n" +
					"Size:                12 B\n" +
					"Listed:              2026-11-19 12:00 UTC to 2026-11-19 13:00 UTC\n" +
					"Not in use because:  the inventory could not be put in use\n",
				stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 was not put in use: the inventory could not be put in use\n" +
					"  to use it: list work again kept to one filesystem (swath list --one-file-system)\n",
				exit: 1,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := map[string][]standInAnswer{commitInventoryRoute: {test.answer}, workByID: {ok(standInWork)}, "GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg": {ok(standInArchive)}}
			if test.inUse != "" {
				routes[workByID] = []standInAnswer{ok(strings.Replace(standInWork, "{", `{"inventory_id": "`+anotherInUse+`", `, 1))}
				routes["GET /api/v1/inventories/"+anotherInUse] = []standInAnswer{ok(`{"id": "` + anotherInUse + `", "status": "completed", "in_use": true, "result": {"current_through": "` + test.inUse + `"}}`)}
			}
			server, stand := serveRoutes(t, routes)

			got := runAgainst(t, server, append([]string{"inventory", "import", "work"}, test.args...)...)
			if test.json != "" {
				if !sameJSON(t, got.stdout, test.json) {
					t.Errorf("stdout = %s, want %s", got.stdout, test.json)
				}
				got.stdout = ""
			}
			got.check(t, test.want)
			sameWrites(t, stand, commitInventoryRoute+" "+test.sent)
		})
	}
}

// TestInventoryImportWaits imports an address whose commit the server answers
// while it reads the listing, and checks what is printed of each end.
func TestInventoryImportWaits(t *testing.T) {
	completed := strings.Replace(standInExternal, `"result": {`, `"created_at": "2026-11-19T14:00:00Z", "result": {"listing_started_at": "2026-11-19T12:00:00Z", "listing_finished_at": "2026-11-19T13:00:00Z",`, 1)
	at := func(status, more string) string {
		return `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "origin": "imported", "files_kept": "in_place", "refreshable": false, "status": "` + status + `", "in_use": false, "progress": null, "result": null, "use_error": null, ` + more + `}`
	}
	running := at("running", `"error": null`)
	const place = "s3://example-inventories/work/"
	for _, test := range []struct {
		name string
		args []string
		end  standInAnswer
		// stdout begins what is printed there.
		stdout, stderr string
		exit           int
	}{
		{name: "completed", end: ok(completed), stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk)\nID: "},
		{
			name:   "failed: the refusal alone",
			end:    ok(at("failed", `"error": {"code": "INVALID_INVENTORY", "message": "the server's own words", "details": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "location": "`+place+`", "reason": "location_unreadable"}, "request_id": null}`)),
			stderr: "error: the server's own words\n  to let the server read it: give the server's account read access to " + place + "\n",
			exit:   1,
		},
		{
			name: "failed for the server's fault",
			end:  ok(at("failed", `"error": {"code": "LISTING_FAILED", "message": "the server's own words", "details": {"reason": "unknown"}, "request_id": null}`)),
			stderr: "error: the server's own words\n  this is a fault in varve; --verbose shows the request\n" +
				"  report it with varve version output at https://github.com/varveio/varve/issues\n",
			exit: 1,
		},
		{name: "canceled", end: ok(at("canceled", `"error": null`)), stdout: "inv_d6jf8q0fctc5g3p2m7k0 canceled\nID: ", exit: 1},
		{
			name:   "interrupted",
			end:    ok(at("interrupted", `"error": null, "interruption_reason": "process_lost", "resumable": false`)),
			stdout: "inv_d6jf8q0fctc5g3p2m7k0 interrupted\nID: ",
			stderr: "error: the listing of work was interrupted: the process that made it ended\n",
			exit:   1,
		},
		{
			name:   "deleted",
			end:    refusal(http.StatusNotFound, "INVENTORY_NOT_FOUND", `{"inventory": "inv_d6jf8q0fctc5g3p2m7k0"}`),
			stderr: "error: the server's own words\n  to see what is recorded: varve inventory list work\n",
			exit:   1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				commitInventoryRoute: {{http.StatusCreated, started(running)}},
				inventoryRoute:       {ok(running), test.end},
				workByID:             {ok(standInWork)},
			})
			got := runAgainst(t, server, "inventory", "import", "work", place, "--no-use")
			if got.exit != test.exit || got.stderr != test.stderr || !strings.HasPrefix(got.stdout, test.stdout) || (test.stdout == "") != (got.stdout == "") {
				t.Errorf("inventory import = %+v, want exit %d, standard error %q and standard output that begins %q", got, test.exit, test.stderr, test.stdout)
			}
			if asked := len(stand.queries(inventoryRoute)); asked != 2 {
				t.Errorf("the inventory was asked for %d times, want 2", asked)
			}
		})
	}
}

// TestInventoryStoredLocation checks that show prints the place of an
// inventory kept in a folder as the server stores it, in text and in TSV.
func TestInventoryStoredLocation(t *testing.T) {
	location := nativeFixturePath("/runs/a")
	item := strings.Replace(inventoryTSVItem, `"s3://example/listing?sig=PRIVATE"`, nativeFixtureQuote(location), 1)
	item = strings.Replace(item, `"listing_finished_at":`, `"listing_started_at":"2026-11-19T11:00:00Z","listing_finished_at":`, 1)
	row := strings.Replace(singleInventoryTSVRow, "s3://example/listing?sig=PRIVATE", strings.ReplaceAll(location, `\`, `\\`), 1)
	server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(item)}})
	got := runAgainst(t, server, "inventory", "show", standInInventoryID)
	if !strings.Contains("\n"+got.stdout, "\nLocation:     "+location+"\n") || got.exit != 0 || got.stderr != "" {
		t.Errorf("inventory show = %+v, want exact Location line %q", got, "Location:     "+location)
	}
	runAgainst(t, server, "inventory", "show", standInInventoryID, "-o", "tsv").check(t, commandRun{stdout: inventoryListTSVHeader + row})
}

// TestExternalFilesystemInventoryUse imports listings of a Filesystem that
// swath wrote at each tier and puts them in use: a stat listing kept to
// one filesystem is put in use, one that is not is refused as
// not_one_filesystem, and a listing of names alone as unreadable, by
// import and by inventory use alike. It checks the server's answers
// through the local client: the rule belongs to the service, whose tests
// cover not_one_filesystem (TestImportPutsItInUse) but not the
// names tier or the refusal by updateStorage. What the command prints of
// these answers is in TestInventoryImport and TestInventoryUse.
func TestExternalFilesystemInventoryUse(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	disk := testtemp.ResolvedDir(t)
	h := thisHost()
	h.locateMount = func(context.Context, string) (mounts.Location, error) {
		return mounts.Location{Point: disk}, nil
	}
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := func(args ...string) (string, string, int) { return recordSessionOn(t, h, home)(args...) }
	if _, stderr, status := run("storage", "add", disk, "--slug", "lab"); status != 0 {
		t.Fatal(stderr)
	}
	for _, tc := range []struct {
		tier   string
		marked bool
		reason string
	}{
		{"stat", true, ""},
		{"stat", false, "not_one_filesystem"},
		{"names", false, "unreadable"},
	} {
		t.Run(tc.tier+"/"+tc.reason, func(t *testing.T) {
			location := filepath.Join(testtemp.ResolvedDir(t), "listing")
			if _, err := swath.List(t.Context(), swath.ListOptions{Source: disk, Output: location, Metadata: tc.tier, OneFileSystem: tc.marked}); err != nil {
				t.Fatal(err)
			}
			wantExit := 0
			if tc.reason != "" {
				wantExit = 1
			}
			// imported imports the listing and checks that it is put in
			// use, or refused with tc.reason and nothing else.
			imported := func(name string) apiv1.Inventory {
				t.Helper()
				stdout, stderr, status := run("inventory", "import", "lab", location, "-o", "json")
				var receipt apiv1.CreateInventoryResult
				if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
					t.Fatalf("%s: %v, %s", name, err, stderr)
				}
				item := receipt.Inventory
				if status != wantExit || item.InUse != (tc.reason == "") || (item.UseError == nil) != (tc.reason == "") {
					t.Fatalf("%s: exit %d, in use %t, use_error %+v", name, status, item.InUse, item.UseError)
				}
				if tc.reason != "" && (item.UseError.Code != "INVENTORY_NOT_USABLE" || item.UseError.Details["reason"] != tc.reason) {
					t.Errorf("%s: use_error = %+v, want INVENTORY_NOT_USABLE/%s", name, item.UseError, tc.reason)
				}
				return item
			}
			item := imported("import")
			if tc.marked {
				if _, stderr, status := run("storage", "edit", "lab", "--no-inventory"); status != 0 {
					t.Fatal(stderr)
				}
			}
			imported("import again")

			stdout, stderr, status := run("inventory", "use", item.ID, "-o", "json")
			if tc.reason == "" {
				var used apiv1.Storage
				if err := json.Unmarshal([]byte(stdout), &used); err != nil || status != 0 || used.InventoryID == nil || *used.InventoryID != item.ID {
					t.Errorf("inventory use: exit %d, %s %s, want %s in use", status, stdout, stderr, item.ID)
				}
				return
			}
			var failure apiv1.Error
			if err := json.Unmarshal([]byte(stderr), &failure); err != nil || status != 1 || failure.Error.Code != "INVENTORY_NOT_USABLE" || failure.Error.Details["reason"] != tc.reason {
				t.Errorf("inventory use: want INVENTORY_NOT_USABLE/%s, got exit %d, %s", tc.reason, status, stderr)
			}
		})
	}
}

// TestInventoryResume checks the resumeInventory inventory resume sends,
// what it prints of the listing it waits for, and how it says a refusal.
func TestInventoryResume(t *testing.T) {
	const resumeRoute = "POST /api/v1/inventories/" + standInInventoryID + "/resume"
	pending := changedInventory(strings.Replace(standInRunning, `"running"`, `"pending"`, 1), true)
	// The inventory was begun with credentials and its Bucket, at an http
	// endpoint, recorded anonymous since: the resume lists in the mode the
	// inventory records, with credentials, so the note is printed.
	const credentialed = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "origin": "server", "files_kept": "in_record", "refreshable": false, "status": "pending", "anonymous": false, "in_use": false, "progress": null, "result": null, "error": null, "use_error": null}`
	const anonymousBucket = `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket", "reader": "server", "protocol": "s3", "anonymous": true, "uri": "s3://archive", "options": {"region": "us-east-1", "endpoint_url": "http://minio.lab.example:9000", "path_style": true}}`
	const unencrypted = "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n  endpoint: http://minio.lab.example:9000\n"
	notResumable := refusal(409, "INVENTORY_NOT_RESUMABLE", `{"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "completed", "reason": "status"}`)

	for _, test := range []struct {
		name   string
		answer standInAnswer
		end    string
		args   []string
		want   commandRun
		json   string
	}{
		{
			name:   "waited for and put in use",
			answer: ok(pending), end: standInInUse,
			want: commandRun{stdout: "Resumed " + standInInventoryID + "\n" + standInInventoryID + " completed (48,210 files, — on disk), in use\n"},
		},
		{
			name:   "an entry it could not read",
			answer: ok(pending), end: unreadListing,
			want: commandRun{
				stdout: "Resumed " + standInInventoryID + "\n" + standInInventoryID + " completed (1 file, 12.0 KiB on disk), in use\n",
				stderr: "note: 1 entry could not be read\n",
			},
		},
		{
			name:   "--no-wait, -o json",
			answer: ok(pending),
			args:   []string{"--no-wait", "-o", "json"},
			json:   pending,
		},
		{
			name:   "credentialed, of a Bucket made anonymous since",
			answer: ok(changedInventory(credentialed, true)),
			args:   []string{"--no-wait"},
			want:   commandRun{stdout: "Resumed " + standInInventoryID + "\n" + standInInventoryID + " pending\n", stderr: unencrypted},
		},
		{
			name:   "credentialed, -o json: no note",
			answer: ok(changedInventory(credentialed, true)),
			args:   []string{"--no-wait", "-o", "json"},
			json:   changedInventory(credentialed, true),
		},
		{
			name:   "not resumable",
			answer: notResumable,
			want:   commandRun{stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be resumed: it is completed\n  to list the storage anew: varve inventory create work\n", exit: 1},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				resumeRoute:    {test.answer},
				inventoryRoute: {ok(cmp.Or(test.end, standInInUse))},
				workByID:       {ok(standInWork)},
				archiveByID:    {ok(anonymousBucket)},
			})

			got := runAgainst(t, server, append([]string{"inventory", "resume", standInInventoryID}, test.args...)...)
			if test.json != "" {
				if !sameJSON(t, got.stdout, test.json) {
					t.Errorf("stdout = %s, want %s", got.stdout, test.json)
				}
				got.stdout = ""
			}
			got.check(t, test.want)
			sameWrites(t, stand, resumeRoute)
		})
	}

	t.Run("not resumable, -o json", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{resumeRoute: {notResumable}, inventoryRoute: {ok(standInInUse)}, workByID: {ok(standInWork)}})
		got := runAgainst(t, server, "inventory", "resume", standInInventoryID, "-o", "json")
		var failure apiv1.Error
		if err := json.Unmarshal([]byte(got.stderr), &failure); err != nil || got.exit != 1 || got.stdout != "" || failure.Error.Code != "INVENTORY_NOT_RESUMABLE" {
			t.Errorf("exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
		}
	})
}
