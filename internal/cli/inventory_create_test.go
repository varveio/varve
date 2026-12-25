// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/localfs"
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
const unreadListing = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "ownership": "managed", "status": "completed", "in_use": true, "attempt": 1, "result": {"allocated_bytes": 12288, "coverage": "truncated", "file_count": 1, "size_bytes": 5, "unmeasured_entries": 0, "unread_entries_only": 1, "unsized_files": 0}, "error": null, "use_error": null}`

// retentionNote is the note of inventory create on work, whose retention
// is two.
const retentionNote = "note: work keeps this listing and the one it replaced, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve storage edit work --inventory-retention all\n"

// TestInventoryCreate checks the createInventory inventory create sends,
// the line it prints of the listing it waited for, the note of the
// storage's retention, and its exit.
func TestInventoryCreate(t *testing.T) {
	const createRoute = "POST /api/v1/storage/work/inventories"
	const inUseLine = "inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, — on disk), in use\n"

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
			name:    "no retention note for an external listing",
			started: strings.Replace(standInInUse, `"managed"`, `"external"`, 1), end: strings.Replace(standInInUse, `"managed"`, `"external"`, 1),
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

// TestInventoryImport checks the importInventory inventory import sends,
// the receipt it prints, and its exit: 1 when the import is not put in
// use although it was asked to be.
func TestInventoryImport(t *testing.T) {
	external := strings.Replace(standInExternal, `"result": {`, `"created_at": "2026-11-19T14:00:00Z", "result": {"listing_started_at": "2026-11-19T12:00:00Z", "listing_finished_at": "2026-11-19T13:00:00Z",`, 1)
	const externalReceipt = "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk)\n" +
		"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
		"Storage:    work\n" +
		"Ownership:  external\n" +
		"Status:     completed\n" +
		"In use:     no\n" +
		"Location:   s3://example-inventories/work/\n" +
		"Created:    2026-11-19 14:00 UTC\n" +
		"Coverage:   full\n" +
		"Files:      3\n" +
		"On disk:    —\n" +
		"Size:       12 B\n" +
		"Listed:     2026-11-19 12:00 UTC to 2026-11-19 13:00 UTC\n"
	detailed := strings.Replace(standInExternal, `"coverage":`, `"artifact_state":"available","listing_started_at":"2026-11-19T13:00:00Z","listing_finished_at":"2026-11-19T13:50:00Z","coverage":`, 1)
	detailed = strings.TrimSuffix(detailed, "}") + `,"created_at":"2026-11-19T14:00:00Z","finished_at":"2026-11-19T14:00:00Z","stored_bytes":3145728}`
	ofLab := strings.Replace(standInExternal, `"result": {"coverage": "full", "file_count": 3, "size_bytes": 12}`,
		`"scope_prefix": "lab", "result": {"artifact_state":"available","listing_started_at":"2026-11-19T13:00:00Z","listing_finished_at":"2026-11-19T13:50:00Z","coverage": "full", "file_count": 3, "size_bytes": 12, "allocated_bytes": 24576, "unsized_files": 0, "unmeasured_entries": 1}`, 1)
	ofLab = strings.TrimSuffix(ofLab, "}") + `,"created_at":"2026-11-19T14:00:00Z","finished_at":"2026-11-19T14:00:00Z"}`
	notUsed := strings.Replace(standInNotUsed, `"ownership": "managed"`, `"ownership": "external"`, 1)
	notUsed = strings.Replace(notUsed, `"result": {`, `"created_at": "2026-11-20T16:00:00Z", "result": {"listing_started_at": "2026-11-20T14:00:00Z", "listing_finished_at": "2026-11-20T15:00:00Z",`, 1)
	notOneFilesystem := strings.Replace(external, `"use_error": null`, `"use_error": {"code": "INVENTORY_NOT_USABLE", "details": {"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "not_one_filesystem", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0"}, "message": "the inventory could not be put in use", "request_id": null}`, 1)
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, _ := json.Marshal(filepath.Join(directory, "listings/work"))
	root := filepath.Join(t.TempDir(), "listings")
	uri, _ := json.Marshal(root)
	// A rooted path is absolute as it is, except on Windows, where it
	// takes the current drive.
	onThisDisk := func(rooted string) string {
		absolute, err := filepath.Abs(rooted)
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(absolute)
		return string(encoded)
	}

	for _, test := range []struct {
		name   string
		args   []string
		answer standInAnswer
		sent   string
		want   commandRun
		json   string
	}{
		{
			name:   "a path, made absolute, with --no-use and --expected-digest",
			args:   []string{"listings/work", "--no-use", "--expected-digest", "sha256:9b"},
			answer: standInAnswer{201, started(external)},
			sent:   `{"expected_manifest_digest":"sha256:9b","location":` + string(relative) + `,"use":false}`,
			want:   commandRun{stdout: externalReceipt},
		},
		{
			name:   "a file:// URI is its absolute path",
			args:   []string{fileuri.FromPath(root) + "/../listings"},
			answer: standInAnswer{201, started(external)},
			sent:   `{"location":` + string(uri) + `}`,
			want:   commandRun{stdout: externalReceipt},
		},
		{
			name:   "an az:// prefix is sent as typed",
			args:   []string{"az://acct/listings/"},
			answer: standInAnswer{201, started(external)},
			sent:   `{"location":"az://acct/listings/"}`,
			want:   commandRun{stdout: externalReceipt},
		},
		{
			name:   "a refusal of an az:// location is the server's",
			args:   []string{"az://acct/listings/"},
			answer: refusal(400, "INVALID_REQUEST", `{"field": "location"}`),
			sent:   `{"location":"az://acct/listings/"}`,
			want:   commandRun{stderr: "error: the server's own words\n", exit: 1},
		},
		{
			name:   "another refusal of the location is the server's",
			args:   []string{"s3://example-inventories/work/"},
			answer: refusal(400, "INVALID_REQUEST", `{"field": "location"}`),
			sent:   `{"location":"s3://example-inventories/work/"}`,
			want:   commandRun{stderr: "error: the server's own words\n", exit: 1},
		},
		{
			name:   "the receipt's every line",
			args:   []string{"/runs/a", "--no-use"},
			answer: standInAnswer{201, started(detailed)},
			sent:   `{"location":` + onThisDisk("/runs/a") + `,"use":false}`,
			want: commandRun{stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk)\n" +
				"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:    work\n" +
				"Ownership:  external\n" +
				"Status:     completed\n" +
				"In use:     no\n" +
				"Location:   s3://example-inventories/work/\n" +
				"Created:    2026-11-19 14:00 UTC\n" +
				"Ended:      2026-11-19 14:00 UTC\n" +
				"Coverage:   full\n" +
				"Files:      3\n" +
				"On disk:    —\n" +
				"Size:       12 B\n" +
				"Listed:     2026-11-19 13:00 UTC to 2026-11-19 13:50 UTC\n"},
		},
		{
			name:   "a listing of a folder notes what On disk leaves out",
			args:   []string{"/runs/a", "--no-use"},
			answer: standInAnswer{201, started(ofLab)},
			sent:   `{"location":` + onThisDisk("/runs/a") + `,"use":false}`,
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, 24.0 KiB on disk), of work:lab\n" +
					"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:    work\n" +
					"Prefix:     work:lab\n" +
					"Ownership:  external\n" +
					"Status:     completed\n" +
					"In use:     no\n" +
					"Location:   s3://example-inventories/work/\n" +
					"Created:    2026-11-19 14:00 UTC\n" +
					"Ended:      2026-11-19 14:00 UTC\n" +
					"Coverage:   full\n" +
					"Files:      3\n" +
					"On disk:    24.0 KiB\n" +
					"Size:       12 B\n" +
					"Listed:     2026-11-19 13:00 UTC to 2026-11-19 13:50 UTC\n",
				stderr: "note: 1 entry under work:lab has no recorded space on disk and is not in On disk\n",
			},
		},
		{
			name:   "a scoped import beside a listing of the whole storage",
			args:   []string{"/listings/work"},
			answer: standInAnswer{201, started(strings.Replace(external, `"in_use": false`, `"in_use": false, "scope_prefix": "lab"`, 1))},
			sent:   `{"location":` + onThisDisk("/listings/work") + `}`,
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk), of work:lab\n" +
					"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:    work\n" +
					"Prefix:     work:lab\n" +
					"Ownership:  external\n" +
					"Status:     completed\n" +
					"In use:     no\n" +
					"Location:   s3://example-inventories/work/\n" +
					"Created:    2026-11-19 14:00 UTC\n" +
					"Coverage:   full\n" +
					"Files:      3\n" +
					"On disk:    —\n" +
					"Size:       12 B\n" +
					"Listed:     2026-11-19 12:00 UTC to 2026-11-19 13:00 UTC\n",
				stderr: "note: inv_d6jf8q0fctc5g3p2m7k0 was not put in use: work has a listing of the whole storage in use\n" +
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
					"Ownership:           external\n" +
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
			args:   []string{"/listings/work"},
			answer: standInAnswer{201, started(notOneFilesystem)},
			sent:   `{"location":` + onThisDisk("/listings/work") + `}`,
			want: commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk)\n" +
					"ID:                  inv_d6jf8q0fctc5g3p2m7k0\n" +
					"Storage:             work\n" +
					"Ownership:           external\n" +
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
			server, stand := serveRoutes(t, map[string][]standInAnswer{importInventoryRoute: {test.answer}, workByID: {ok(standInWork)}})

			got := runAgainst(t, server, append([]string{"inventory", "import", "work"}, test.args...)...)
			if test.json != "" {
				if !sameJSON(t, got.stdout, test.json) {
					t.Errorf("stdout = %s, want %s", got.stdout, test.json)
				}
				got.stdout = ""
			}
			got.check(t, test.want)
			sameWrites(t, stand, importInventoryRoute+" "+test.sent)
		})
	}
}

// TestInventoryImportRefusal checks how inventory import says the
// server's refusal of a listing: a location typed with a credential is
// not echoed, in text or in JSON, though the command line sends the
// location cleaned to a path the server names; an ordinary filename with
// "@" is named; and a listing of a folder not kept to one filesystem gets
// the step of how to list it again.
func TestInventoryImportRefusal(t *testing.T) {
	dir, err := physicalWorkingDir()
	if err != nil {
		t.Fatal(err)
	}
	relative := "/" + strings.Trim(dir, "/") + "/HTTPS:/user:DEMO_TOKEN@host/listing"
	const notAListing = "no listing that Varve can read is at "
	const scoped = " is of part of the storage, not of the whole of it"
	const stepScoped = "  to import it: list the folder again kept to one filesystem (swath list --one-file-system)\n"

	for _, test := range []struct {
		typed, sent string
		// message is the server's message after the location, details
		// its details after the location.
		message, details string
		// named is how the command names the location, and stderr what
		// it prints, with @@ for named.
		named, stderr string
	}{
		{"//user:DEMO_TOKEN@host/listing", "/user:DEMO_TOKEN@host/listing", "", `"reason": "not_a_listing"`, "the location", "error: " + notAListing + "@@\n"},
		{"/missing@2026", "/missing@2026", "", `"reason": "not_a_listing"`, "/missing@2026", "error: " + notAListing + "@@\n"},
		{"HTTPS://user:DEMO_TOKEN@host/listing", relative, "", `"reason": "not_a_listing"`, "the location", "error: " + notAListing + "@@\n"},
		{"/listing", "/listing", scoped, `"reason": "scoped", "cause": "not_one_filesystem"`, "/listing", "error: the listing at @@" + scoped + "\n" + stepScoped},
		{"//user:DEMO_TOKEN@host/listing", "/user:DEMO_TOKEN@host/listing", scoped, `"reason": "scoped", "cause": "not_one_filesystem"`, "the location", "error: the listing at @@" + scoped + "\n" + stepScoped},
	} {
		t.Run(test.typed+test.message, func(t *testing.T) {
			location, _ := json.Marshal(test.sent)
			message := notAListing + test.sent
			if test.message != "" {
				message = "the listing at " + test.sent + test.message
			}
			text, _ := json.Marshal(message)
			refused := standInAnswer{400, `{"error": {"code": "INVALID_INVENTORY", "message": ` + string(text) + `, "details": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "location": ` + string(location) + `, ` + test.details + `}, "request_id": null}}`}
			server, stand := serveRoutes(t, map[string][]standInAnswer{importInventoryRoute: {refused}})

			runAgainstOn(t, posixHost(), server, "inventory", "import", "work", test.typed).check(t, commandRun{
				stderr: strings.ReplaceAll(test.stderr, "@@", test.named),
				exit:   1,
			})

			asJSON := runAgainstOn(t, posixHost(), server, "inventory", "import", "work", test.typed, "-o", "json")
			var refusal struct {
				Error struct {
					Message string         `json:"message"`
					Details map[string]any `json:"details"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(asJSON.stderr), &refusal); err != nil || asJSON.exit != 1 || asJSON.stdout != "" {
				t.Fatalf("-o json: %+v (%v)", asJSON, err)
			}
			wantMessage, wantLocation := strings.ReplaceAll(message, test.sent, test.named), test.sent
			if test.named == "the location" {
				wantLocation = "[redacted]"
			}
			if refusal.Error.Message != wantMessage || refusal.Error.Details["location"] != wantLocation {
				t.Errorf("-o json: message %q, details.location %q; want %q, %q", refusal.Error.Message, refusal.Error.Details["location"], wantMessage, wantLocation)
			}
			if strings.Contains(asJSON.stderr, "DEMO_TOKEN") {
				t.Errorf("-o json: %q echoes the secret", asJSON.stderr)
			}

			sent := importInventoryRoute + ` {"location":` + string(location) + `}`
			sameWrites(t, stand, sent, sent)
		})
	}
}

// TestInventoryStoredLocation checks that a file URI typed for import is
// sent as the native path, and that import and show print that location
// as the server stores it, in text and in TSV.
func TestInventoryStoredLocation(t *testing.T) {
	operand := nativeFixtureURI("/runs/a")
	location := nativeFixturePath("/runs/a")
	stored := nativeFixtureQuote(location)
	item := strings.Replace(inventoryTSVItem, `"s3://example/listing?sig=PRIVATE"`, stored, 1)
	item = strings.Replace(item, `"listing_finished_at":`, `"listing_started_at":"2026-11-19T11:00:00Z","listing_finished_at":`, 1)
	row := strings.Replace(singleInventoryTSVRow, "s3://example/listing?sig=PRIVATE", strings.ReplaceAll(location, `\`, `\\`), 1)
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		importInventoryRoute: {{201, started(item)}},
		inventoryRoute:       {ok(item)},
	})

	for _, command := range []struct {
		name string
		args []string
	}{
		{"import", []string{"inventory", "import", "work", operand}},
		{"show", []string{"inventory", "show", standInInventoryID}},
	} {
		t.Run(command.name, func(t *testing.T) {
			got := runAgainst(t, server, command.args...)
			if !strings.Contains("\n"+got.stdout, "\nLocation:   "+location+"\n") {
				t.Errorf("stdout = %q, want exact Location line %q", got.stdout, "Location:   "+location)
			}
			if got.exit != 0 || got.stderr != "" || strings.Contains(got.stdout, "PRIVATE") || strings.Contains(got.stderr, "PRIVATE") {
				t.Errorf("exit %d, stdout %q, stderr %q, want success with no PRIVATE and empty stderr", got.exit, got.stdout, got.stderr)
			}
		})
		t.Run(command.name+" TSV", func(t *testing.T) {
			runAgainst(t, server, append(command.args, "-o", "tsv")...).check(t, commandRun{
				stdout: inventoryListTSVHeader + row,
			})
		})
	}
	sent := importInventoryRoute + ` {"location":` + stored + `}`
	sameWrites(t, stand, sent, sent)
}

// TestExternalFilesystemInventoryUse imports listings of a Filesystem that
// swath wrote at each tier and puts them in use: a stat listing kept to
// one filesystem is put in use, one that is not is refused as
// not_one_filesystem, and a listing of names alone as unreadable, by
// import and by inventory use alike. It checks the server's answers
// through the local client: the rule belongs to the service, whose tests
// cover not_one_filesystem (TestImportInventoryPutsItInUse) but not the
// names tier or the refusal by updateStorage. What the command prints of
// these answers is in TestInventoryImport and TestInventoryUse.
func TestExternalFilesystemInventoryUse(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	disk := testtemp.ResolvedDir(t)
	t.Cleanup(localfs.UseMountLocator(func(context.Context, string) (mounts.Location, error) {
		return mounts.Location{Point: disk}, nil
	}))
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := func(args ...string) (string, string, int) { return recordSession(t, home)(args...) }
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
	const credentialed = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "ownership": "managed", "status": "pending", "anonymous": false, "in_use": false, "progress": null, "result": null, "error": null, "use_error": null}`
	const anonymousBucket = `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket", "protocol": "s3", "anonymous": true, "settings": {"bucket": "archive", "region": "us-east-1", "endpoint_url": "http://minio.lab.example:9000", "path_style": true, "profile": null}}`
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
