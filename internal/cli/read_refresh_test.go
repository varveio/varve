// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/varveio/varve/internal/localfs"
)

const readRefreshDisk = "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0"

func readRefreshRoutes() map[string][]standInAnswer {
	const disk = `{"id":"fs_d6jc2s8fctc5g3p2m7g0","slug":"work","kind":"filesystem","live_listing":true,
		"inventory_id":"` + standInInventoryID + `","filesystem":{"path":"/mnt/work","machine_id":"mch_d6jc2rofctc5g3p2m7f0"}}`
	return map[string][]standInAnswer{
		"GET /api/v1/storage/work":                      {ok(disk)},
		"GET /api/v1/record":                            {ok(`{"own_machine":` + standInMachine + `}`)},
		"GET /api/v1/machines/mch_d6jc2rofctc5g3p2m7f0": {ok(standInMachine)},
		"GET /api/v1/inventories/" + standInInventoryID: {ok(`{"origin":"server","files_kept":"in_record","refreshable":true,"status":"completed","in_use":true}`)},
		"POST /api/v1/paths/query":                      {ok(`{"items":[]}`)},
	}
}

// TestReadRefreshRefusals runs du, ls and patterns with --refresh through
// an endpoint, and checks that each refusal is printed in full, with the
// step that reads the target another way, before any figure is read and,
// unless the refresh was sent, before anything is written. A Filesystem
// target is checked first by a live listing of one entry, whose refusal
// names what blocks the refresh; the refresh is sent when it finds the
// path missing, which the refresh records.
func TestReadRefreshRefusals(t *testing.T) {
	const refresh = "POST " + readRefreshDisk + "/path/refresh"
	const entries = "GET " + readRefreshDisk + "/entries"
	invalidPath := func(path, message, reason string) standInAnswer {
		details := `{"path": "` + path + `"}`
		if reason != "" {
			details = `{"path": "` + path + `", "reason": "` + reason + `"}`
		}
		return standInAnswer{http.StatusBadRequest, `{"error": {"code": "INVALID_PATH", "message": ` + strconv.Quote(message) + `, "details": ` + details + `, "request_id": null}}`}
	}
	listed := ok(`{"items":[],"listing":{"source":"live"},"warnings":[]}`)
	const inUse = `"` + standInInventoryID + `"`
	lakeBucket := func(reader, invID, inventory string) func(map[string][]standInAnswer) {
		return func(routes map[string][]standInAnswer) {
			routes["GET /api/v1/storage/lake"] = []standInAnswer{ok(`{"id":"bk_d6jc2s8fctc5g3p2m7g0","slug":"lake","kind":"bucket","reader":"` + reader + `","protocol":"s3","live_listing":true,
				"inventory_id":` + invID + `,"uri":"s3://lake","options":{"region":"us-east-1","endpoint_url":"https://objects.example.com"}}`)}
			routes["GET /api/v1/inventories/"+standInInventoryID] = []standInAnswer{ok(inventory)}
		}
	}
	serverBucket := func(inventory string) func(map[string][]standInAnswer) {
		return lakeBucket("server", inUse, inventory)
	}
	onClient := func(invID, inventory string) func(map[string][]standInAnswer) {
		return lakeBucket("client", invID, inventory)
	}
	// readOnly has the server serve its record read-only, after edit.
	readOnly := func(edit func(map[string][]standInAnswer)) func(map[string][]standInAnswer) {
		return func(routes map[string][]standInAnswer) {
			edit(routes)
			routes["GET /api/v1/record"] = []standInAnswer{ok(`{"own_machine":` + standInMachine + `,"server":{"read_only":true}}`)}
		}
	}
	const serverListed = `"origin":"server","files_kept":"in_record","refreshable":true`
	const importedInPlace = `"origin":"imported","files_kept":"in_place","refreshable":false`
	const clientListed = `{"origin":"client","files_kept":"in_record","refreshable":true,"status":"completed","in_use":true}`
	const bucketImported = `{` + importedInPlace + `,"status":"completed","in_use":true}`
	const createLake = "  to take an inventory: varve inventory create lake\n"
	replace := func(route, old, new string) func(map[string][]standInAnswer) {
		return func(routes map[string][]standInAnswer) {
			routes[route][0].body = strings.Replace(routes[route][0].body, old, new, 1)
		}
	}
	measured := func(kind string) standInAnswer {
		return ok(`{"source":"live","inventory_id":null,"updated_count":1,"unchanged":[],"unchanged_count":0,"registration":{"path":"data","observation":{"kind":"` + kind + `","coverage":"full","source":"live"}}}`)
	}

	for _, test := range []struct {
		name string
		args []string
		edit func(map[string][]standInAnswer)
		// token, when set, is VARVE_TOKEN, which the command line hides
		// wherever it would print it.
		token string
		// live is the answer of the live listing of one entry, and
		// receipt that of the refresh; neither is asked when unset.
		live, receipt standInAnswer
		stderr        string
	}{
		{name: "no inventory", args: []string{"du", "work:data"}, edit: replace("GET /api/v1/storage/work", `"`+standInInventoryID+`"`, "null"),
			stderr: "error: work has no inventory in use\n  to read it live: varve du --live work:data\n"},
		{name: "root", args: []string{"du", "work:"},
			stderr: "error: --refresh needs a folder or prefix below the storage root\n  to take an inventory: varve inventory create work\n"},
		{name: "live listing off", args: []string{"patterns", "work:data"}, edit: replace("GET /api/v1/storage/work", `"live_listing":true`, `"live_listing":false`),
			stderr: "error: work is not read live\n  to allow live reads: varve storage edit work --live-listing\n"},
		{name: "another machine", args: []string{"du", "work:data"}, edit: replace("GET /api/v1/record", standInMachine, "null"),
			stderr: "error: the disk is on another machine\n  to list it on devbox: varve inventory create work\n"},
		{name: "an imported inventory", args: []string{"du", "work:data"}, edit: replace("GET /api/v1/inventories/"+standInInventoryID, serverListed, importedInPlace),
			stderr: "error: the inventory in use was imported\n  to read it live: varve du --live work:data\n"},
		{name: "an inventory no longer in use", args: []string{"du", "work:data"}, edit: replace("GET /api/v1/inventories/"+standInInventoryID, `"in_use":true`, `"in_use":false`),
			stderr: "error: the selected inventory is no longer in use\n  to read it live: varve du --live work:data\n"},
		{name: "--read-large on a disk", args: []string{"patterns", "work:data", "--read-large"},
			stderr: "error: --read-large reads the inventory of a Bucket alone\n"},
		{name: "a Bucket with an imported inventory, --read-large", args: []string{"patterns", "lake:data/", "--read-large"}, edit: serverBucket(bucketImported),
			stderr: "error: the inventory in use was imported\n  to read it live: varve patterns --live lake:data/\n"},
		// The server reads no such Bucket for --live, which is refused.
		{name: "a Bucket read on the client, no inventory", args: []string{"ls", "lake:data/"}, edit: onClient("null", clientListed),
			stderr: "error: lake has no inventory in use\n" + createLake},
		{name: "a Bucket read on the client, a key", args: []string{"du", "lake:data"}, edit: onClient(inUse, clientListed),
			stderr: "error: --refresh needs a Bucket prefix ending in /\n" + createLake},
		{name: "a Bucket read on the client, an imported inventory", args: []string{"du", "lake:data/"}, edit: onClient(inUse, bucketImported),
			stderr: "error: the inventory in use was imported\n" + createLake},
		{name: "a Bucket read on the client, an inventory no longer in use", args: []string{"du", "lake:data/"}, edit: onClient(inUse, strings.Replace(clientListed, `"in_use":true`, `"in_use":false`, 1)),
			stderr: "error: the selected inventory is no longer in use\n" + createLake},
		// A read-only server refuses every step a refused refresh gives.
		{name: "read-only, a Bucket read on the client, no inventory", args: []string{"ls", "lake:data/"}, edit: readOnly(onClient("null", clientListed)),
			stderr: "error: lake has no inventory in use\n"},
		{name: "read-only, a Bucket read on the client, an imported inventory", args: []string{"patterns", "lake:data/"}, edit: readOnly(onClient(inUse, bucketImported)),
			stderr: "error: the inventory in use was imported\n"},
		{name: "read-only, a Bucket the server reads", args: []string{"du", "lake:data"}, edit: readOnly(serverBucket(bucketImported)),
			stderr: "error: --refresh needs a Bucket prefix ending in /\n"},
		{name: "read-only, root", args: []string{"du", "work:"}, edit: readOnly(func(map[string][]standInAnswer) {}),
			stderr: "error: --refresh needs a folder or prefix below the storage root\n"},
		{name: "read-only, live listing off", args: []string{"ls", "work:data"}, edit: readOnly(replace("GET /api/v1/storage/work", `"live_listing":true`, `"live_listing":false`)),
			stderr: "error: work is not read live\n"},
		{name: "a file", args: []string{"du", "work:data/sibling"}, live: invalidPath("data/sibling", "selected path is not a container", "not_a_folder"),
			stderr: "error: --refresh needs a folder on this Filesystem\n  to list the parent folder live: varve ls --live work:data\n"},
		{name: "below a file", args: []string{"du", "work:data/sub"}, live: invalidPath("data/sub", `selected path is below a file at "data"`, ""),
			stderr: "error: --refresh needs a folder on this Filesystem\n  to list the parent folder live: varve ls --live work:\n"},
		{name: "below a file the token hides", args: []string{"du", "work:data/sub"}, token: "data", live: invalidPath("data/sub", `selected path is below a file at "data"`, ""),
			stderr: "error: --refresh could not verify a folder on this Filesystem\n  to list the Filesystem root live: varve ls --live work:\n"},
		{name: "below a file, as an older server says it", args: []string{"du", "work:data/sub"}, live: invalidPath("data/sub", "selected path does not exist", ""),
			stderr: "error: --refresh could not verify a folder on this Filesystem\n  to list the Filesystem root live: varve ls --live work:\n"},
		{name: "a missing folder is left to the refresh", args: []string{"patterns", "work:data"}, live: invalidPath("data", localfs.ListingMissingPathMessage, ""),
			receipt: refusal(http.StatusUnprocessableEntity, "INCOMPLETE_COVERAGE", `{"truncated_count":1,"not_reached_count":0}`),
			stderr:  "error: the server's own words\n  to read it live: varve patterns --live work:data\n"},
		{name: "an incomplete walk", args: []string{"patterns", "work:data"}, live: listed,
			receipt: refusal(http.StatusUnprocessableEntity, "INCOMPLETE_COVERAGE", `{"truncated_count":1,"not_reached_count":0}`),
			stderr:  "error: the server's own words\n  to read it live: varve patterns --live work:data\n"},
		{name: "a measurement kept, the inventory not updated", args: []string{"du", "work:data"}, live: listed,
			receipt: ok(`{"source":"live","inventory_id":null}`),
			stderr:  "error: the path was measured, but it kept its previous measurement and the inventory in use was not updated\n  to read it live: varve du --live work:data\n"},
		{name: "a measurement saved, the inventory not updated", args: []string{"du", "work:data"}, live: listed,
			receipt: measured("directory"),
			stderr:  "error: the path was measured and its measurement saved, but the inventory in use was not updated\n  to read it live: varve du --live work:data\n"},
		{name: "a file measured, the inventory not updated", args: []string{"du", "work:data"}, live: listed,
			receipt: measured("file"),
			stderr:  "error: the path was measured and its measurement saved, but the inventory in use was not updated\n  to list the parent folder live: varve ls --live work:\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := readRefreshRoutes()
			if test.edit != nil {
				test.edit(routes)
			}
			if test.token != "" {
				t.Setenv("VARVE_TOKEN_FILE", "")
				t.Setenv("VARVE_TOKEN", test.token)
			}
			var writes []string
			if test.live.status != 0 {
				routes[entries] = []standInAnswer{test.live}
			}
			if test.receipt.status != 0 {
				routes[refresh] = []standInAnswer{test.receipt}
				writes = append(writes, refresh+"?path="+strings.TrimPrefix(test.args[1], "work:")+` {"require_full":true}`)
			}

			server, stand := serveRoutes(t, routes)
			runAgainst(t, server, append(test.args, "--refresh")...).check(t, commandRun{stderr: test.stderr, exit: 1})
			stepsAccepted(t, test.stderr)
			sameWrites(t, stand, writes...)
			for _, operation := range []string{"usage", "path-patterns", "entries"} {
				queries := stand.queries("GET " + readRefreshDisk + "/" + operation)
				if operation == "entries" && test.live.status != 0 {
					if want := "path=" + url.QueryEscape(strings.TrimPrefix(test.args[1], "work:")) + "&source=live&limit=1"; len(queries) != 1 || queries[0] != want {
						t.Errorf("entries requests = %q, want only the live check %q", queries, want)
					}
				} else if len(queries) != 0 {
					t.Errorf("the refusal made the %s read: %q", operation, queries)
				}
			}
		})
	}
}

// stepsAccepted fails the test for each step of stderr whose varve
// command line the command tree refuses, so that a refusal never offers
// a command the CLI would reject.
func stepsAccepted(t *testing.T, stderr string) {
	t.Helper()
	for line := range strings.Lines(stderr) {
		_, command, ok := strings.Cut(strings.TrimSuffix(line, "\n"), ": varve ")
		if !ok || !strings.HasPrefix(line, "  ") {
			continue
		}
		words, ok := exampleWords(command)
		if !ok {
			t.Errorf("step %q: not a command line this test reads", line)
			continue
		}
		if err := prepareLine(words); err != nil {
			t.Errorf("step %q: %v", line, err)
		}
	}
}

// TestReadRefreshThenReads runs du with --refresh through an endpoint
// where the refresh reads the folder live and writes it into the
// inventory in use: du then reads the folder from that inventory and
// prints it, after one refresh that requires a full read.
func TestReadRefreshThenReads(t *testing.T) {
	const refresh = "POST " + readRefreshDisk + "/path/refresh"
	const usage = "GET " + readRefreshDisk + "/usage"
	routes := readRefreshRoutes()
	routes["GET "+readRefreshDisk+"/entries"] = []standInAnswer{ok(`{"items":[],"listing":{"source":"live"},"warnings":[]}`)}
	routes[refresh] = []standInAnswer{ok(`{"source":"live","inventory_id":"` + standInInventoryID + `","updated_count":1,"unchanged":[],"unchanged_count":0}`)}
	routes[usage] = []standInAnswer{ok(`{"storage_id":"fs_d6jc2s8fctc5g3p2m7g0","path":"data","kind":"directory","coverage":"full","inventory_id":"` + standInInventoryID + `","observed_at":"2026-11-29T09:06:00.000000000Z","current_through":"2026-11-29T09:06:00.000000000Z",
		"subtree":{"file_count":2,"size_bytes":10,"allocated_bytes":8192},"children":[{"path":"data/sub","display_name":"sub","kind":"directory","subtree":{"file_count":2,"size_bytes":10,"allocated_bytes":8192},"children":[]}]}`)}
	server, stand := serveRoutes(t, routes)

	got := runAgainst(t, server, "du", "work:data", "--refresh")
	got.check(t, commandRun{stdout: withInventoryAge("Inventory as of 2026-11-29 09:06 UTC · @AGE@\n"+
		"PATH       FILES  ON DISK\n"+
		"work:data      2  8.0 KiB\n"+
		"sub            2  8.0 KiB\n", got.stdout)})
	// The refresh, then the query of the paths under data measured after
	// the inventory, which finds none.
	sameWrites(t, stand, refresh+`?path=data {"require_full":true}`,
		`POST /api/v1/paths/query {"filter":{"query":"refreshed:\u003e=2026-11-29T09:06:00.000001Z","storage_ids":["fs_d6jc2s8fctc5g3p2m7g0"],"under_path":"data"},"limit":1000,"sort":"path"}`)
	if asked := stand.queries(usage); len(asked) != 1 || asked[0] != "path=data&depth=1" {
		t.Errorf("usage asked %q, want once path=data&depth=1", asked)
	}
}

// TestPatternsSayTheyRefreshed runs patterns with --refresh: a note says the
// folder was refreshed, as the line above the report gives the age of the
// whole inventory, and tsv has none. --read-large of a disk is refused by the
// name of its flag, before any read.
func TestPatternsSayTheyRefreshed(t *testing.T) {
	const measure = `{"file_count":0,"size_bytes":0,"allocated_bytes":0}`
	const patterns = "GET " + readRefreshDisk + "/path-patterns"
	routes := readRefreshRoutes()
	routes["GET "+readRefreshDisk+"/entries"] = []standInAnswer{ok(`{"items":[],"listing":{"source":"live"},"warnings":[]}`)}
	routes["GET "+readRefreshDisk+"/usage"] = []standInAnswer{ok(`{"path":"data","kind":"directory","coverage":"full","inventory_id":"` + standInInventoryID + `","subtree":` + measure + `}`)}
	routes["POST "+readRefreshDisk+"/path/refresh"] = []standInAnswer{ok(`{"source":"live","inventory_id":"` + standInInventoryID + `","updated_count":1,"unchanged":[],"unchanged_count":0}`)}
	routes[patterns] = []standInAnswer{ok(`{"storage_id":"fs_d6jc2s8fctc5g3p2m7g0","path":"data","inventory_id":"` + standInInventoryID + `","observed_at":"2026-11-29T09:06:00.000000000Z","coverage":"full","algorithm_version":"sample-frozen-22","abstained":true,"rows":[],"subtree":` + measure + `,"direct":` + measure + `,"covered":` + measure + `,"outside":` + measure + `,"descriptors":` + measure + `}`)}
	server, stand := serveRoutes(t, routes)

	const note = "note: refreshed work:data in the inventory in use\n"
	if got := runAgainst(t, server, "patterns", "work:data", "--refresh"); got.exit != 0 || strings.Count(got.stderr, note) != 1 {
		t.Errorf("--refresh: got %+v, want %q once", got, note)
	}
	if got := runAgainst(t, server, "patterns", "work:data", "--refresh", "-o", "tsv"); got.exit != 0 || got.stderr != "" {
		t.Errorf("--refresh -o tsv: got %+v, want no note", got)
	}

	read := len(stand.queries(patterns))
	runAgainst(t, server, "patterns", "work:data", "--read-large").check(t, commandRun{exit: 1, stderr: "error: --read-large reads the inventory of a Bucket alone\n"})
	if asked := stand.queries(patterns); len(asked) != read {
		t.Errorf("--read-large read the patterns: %q", asked[read:])
	}
}

const readRefreshDirectoryBucket = "/api/v1/storage/bk_d6jc2s8fctc5g3p2m7g0"

func directoryBucketReadRoutes() map[string][]standInAnswer {
	const bucket = `{"id":"bk_d6jc2s8fctc5g3p2m7g0","slug":"lake","kind":"bucket","reader":"server","protocol":"s3","live_listing":true,
		"inventory_id":"` + standInInventoryID + `","uri":"s3://logs--use1-az4--x-s3","options":{"region":"us-east-1"}}`
	return map[string][]standInAnswer{
		"GET /api/v1/storage/lake":                      {ok(bucket)},
		"GET /api/v1/inventories/" + standInInventoryID: {ok(`{"origin":"imported","files_kept":"in_place","refreshable":false,"status":"completed"}`)},
		"POST /api/v1/paths/query":                      {ok(`{"items":[]}`)},
	}
}

func TestReadRefreshDirectoryBucketRefusal(t *testing.T) {
	for _, name := range []string{"du", "patterns", "ls"} {
		t.Run(name, func(t *testing.T) {
			server, stand := serveRoutes(t, directoryBucketReadRoutes())
			got := runAgainst(t, server, name, "lake:prefix/", "--refresh")

			const want = "  to import a fresh listing: varve inventory import lake LOCATION\n"
			if got.exit != 1 || got.stdout != "" || !strings.HasSuffix(got.stderr, want) ||
				strings.Contains(got.stderr, "--live") || strings.Contains(got.stderr, "inventory create") {
				t.Errorf("exit %d, stdout %q, stderr %q, want refusal offering %q", got.exit, got.stdout, got.stderr, want)
			}
			sameWrites(t, stand)
		})
	}
}

// TestStepsWithoutTheRecord refuses --refresh, and notes an old inventory,
// through a server that stalls on the record or fails to read it. Such a
// server is taken not to be read-only, so the steps are printed.
func TestStepsWithoutTheRecord(t *testing.T) {
	const listing = `{"items":[{"display_name":"a","kind":"object"}],"listing":{"source":"inventory","inventory_id":"` + standInInventoryID +
		`","observed_at":"2026-12-01T09:04:00.000000000Z","current_through":"2026-12-01T09:04:00.000000000Z","coverage":"full"},"warnings":[]}`
	for _, test := range []struct {
		name   string
		stalls bool
		record standInAnswer
	}{
		// Waited for, the record would have the steps left out.
		{"stalled", true, ok(`{"own_machine":` + standInMachine + `,"server":{"read_only":true}}`)},
		{"failed", false, refusal(http.StatusInternalServerError, "INTERNAL", `{}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := directoryBucketReadRoutes()
			maps.Copy(routes, readRefreshRoutes())
			routes["GET /api/v1/record"] = []standInAnswer{test.record}
			routes["GET "+readRefreshDisk+"/entries"] = []standInAnswer{ok(listing)}
			routes["GET "+readRefreshDirectoryBucket+"/entries"] = []standInAnswer{ok(listing)}
			stand, _ := serveRoutes(t, routes)
			server, _ := proxied(t, stand, before(func(r *http.Request) {
				if test.stalls && r.URL.Path == "/api/v1/record" {
					select {
					case <-r.Context().Done():
					case <-time.After(10 * time.Second):
					}
				}
			}))
			h := thisHost()
			if test.stalls {
				h.stepsWait = 50 * time.Millisecond
			}

			runAgainstOn(t, h, server, "du", "lake:prefix/", "--refresh").check(t, commandRun{
				stderr: "error: Varve cannot list lake: it is an S3 directory bucket, which Varve does not read live\n" +
					"  to import a fresh listing: varve inventory import lake LOCATION\n", exit: 1})

			// Knowing the disk's machine, the note of work would offer --refresh.
			for target, step := range map[string]string{
				"lake:prefix/": "to import a fresh listing: varve inventory import lake LOCATION",
				"work:data":    "to read it live: varve ls --live work:data",
			} {
				aged := runAged(t, h, nil, server.URL, time.Date(2026, 12, 8, 9, 4, 0, 0, time.UTC), true, "ls", target)
				if want := "note: the inventory is at least 7 days old\n  " + step + "\n"; aged.exit != 0 || aged.stderr != want {
					t.Errorf("ls %s: exit %d, stderr %q, want %q", target, aged.exit, aged.stderr, want)
				}
			}
		})
	}
}

func TestInventoryAgeReports(t *testing.T) {
	const stamp = `"2026-12-01T09:04:00.000000000Z"`
	const measure = `{"file_count":0,"size_bytes":0,"allocated_bytes":0}`
	listed := time.Date(2026, 12, 1, 9, 4, 0, 0, time.UTC)
	for _, name := range []string{"du", "patterns", "ls"} {
		for _, test := range []struct {
			label, format, wantAge, wantFlag string
			wait                             time.Duration
			terminal, imported, readOnly     bool
		}{
			{"fresh", "table", "6d ago", "", 7*24*time.Hour - time.Nanosecond, true, false, false},
			{"threshold", "table", "7d ago", "--refresh", 7 * 24 * time.Hour, true, false, false},
			{"older imported", "table", "29d ago", "--live", 29 * 24 * time.Hour, true, true, false},
			{"older directory bucket import", "table", "7d ago", "", 7 * 24 * time.Hour, true, true, false},
			{"redirected", "table", "29d ago", "", 29 * 24 * time.Hour, false, false, false},
			{"json", "json", "", "", 29 * 24 * time.Hour, true, false, false},
			{"tsv", "tsv", "", "", 29 * 24 * time.Hour, true, false, false},
			{"older, a read-only server", "table", "29d ago", "", 29 * 24 * time.Hour, true, false, true},
			{"older imported, a read-only server", "table", "29d ago", "", 29 * 24 * time.Hour, true, true, true},
		} {
			t.Run(name+"/"+test.label, func(t *testing.T) {
				routes := readRefreshRoutes()
				storagePath, target := readRefreshDisk, "work:data"
				directoryBucket := test.label == "older directory bucket import"
				if directoryBucket {
					routes = directoryBucketReadRoutes()
					storagePath, target = readRefreshDirectoryBucket, "lake:prefix/"
				}

				const base = `"inventory_id":"` + standInInventoryID + `","observed_at":` + stamp + `,"coverage":"full"`
				routes["GET "+storagePath+"/usage"] = []standInAnswer{ok(`{"storage_id":"fs_d6jc2s8fctc5g3p2m7g0","path":"data","kind":"directory",` + base + `,"subtree":` + measure + `}`)}
				routes["GET "+storagePath+"/path-patterns"] = []standInAnswer{ok(`{"storage_id":"fs_d6jc2s8fctc5g3p2m7g0","path":"data",` + base + `,"algorithm_version":"sample-frozen-22","abstained":true,"rows":[],"subtree":` + measure + `,"direct":` + measure + `,"covered":` + measure + `,"outside":` + measure + `,"descriptors":` + measure + `}`)}
				// A folder or key prefix an inventory has holds a row.
				item := `{"display_name":"a","kind":"file"}`
				if directoryBucket {
					item = `{"display_name":"a","kind":"object"}`
				}
				routes["GET "+storagePath+"/entries"] = []standInAnswer{ok(`{"items":[` + item + `],"listing":{"source":"inventory",` + base + `},"warnings":[]}`)}
				if test.imported {
					routes["GET /api/v1/inventories/"+standInInventoryID] = []standInAnswer{ok(`{"origin":"imported","files_kept":"in_place","refreshable":false,"status":"completed"}`)}
				}

				if test.readOnly {
					routes["GET /api/v1/record"] = []standInAnswer{ok(`{"own_machine":` + standInMachine + `,"server":{"read_only":true}}`)}
				}

				server, stand := serveRoutes(t, routes)
				args := []string{name, target, "-o", test.format}
				if name == "du" {
					args = append(args, "-d", "0")
				}
				got := runAged(t, thisHost(), nil, server.URL, listed.Add(test.wait), test.terminal, args...)
				stdout, stderr := bytes.NewBufferString(got.stdout), bytes.NewBufferString(got.stderr)
				if got.exit != 0 {
					t.Fatalf("exit %d: %s", got.exit, stderr)
				}
				// The note reads only the inventory: an endpoint's live
				// listing of the folder is not asked for it.
				if queries := stand.queries("GET " + storagePath + "/entries"); name == "ls" && (len(queries) != 1 || strings.Contains(queries[0], "source=")) {
					t.Errorf("entries queries = %q, want exactly one without source", queries)
				}

				if test.wantAge == "" {
					if strings.Contains(stdout.String(), "Inventory as of") || strings.Contains(stdout.String(), "ago") {
						t.Errorf("machine output contains inventory age: %s", stdout)
					}
				} else if header := "Inventory as of 2026-12-01 09:04 UTC · " + test.wantAge + "\n"; !strings.HasPrefix(stdout.String(), header) {
					t.Errorf("stdout = %q, want first line %q", stdout, header)
				}

				if directoryBucket {
					const want = "note: the inventory is at least 7 days old\n  to import a fresh listing: varve inventory import lake LOCATION\n"
					if stderr.String() != want {
						t.Errorf("stderr = %q, want %q", stderr, want)
					}
				} else if test.readOnly {
					// The server refuses each step that would renew the listing.
					if want := "note: the inventory is at least 7 days old\n"; stderr.String() != want {
						t.Errorf("stderr = %q, want %q", stderr, want)
					}
				} else if test.wantFlag == "" {
					if stderr.Len() != 0 {
						t.Errorf("unexpected stderr: %s", stderr)
					}
				} else {
					rerun := "varve " + name + " " + test.wantFlag
					if name == "du" {
						rerun += " --depth=0"
					}
					rerun += " --output=table work:data"
					if strings.Count(stderr.String(), "note: the inventory is at least 7 days old") != 1 ||
						!strings.HasSuffix(stderr.String(), rerun+"\n") {
						t.Errorf("stderr = %q, want one stale note with %q", stderr, rerun)
					}
				}
				if test.label == "fresh" || test.label == "threshold" {
					t.Logf("stdout:\n%s stderr:\n%s", stdout, stderr)
				}
			})
		}
	}
}

// TestInventoryAgeOfABucketReadOnClient checks the note of an imported
// inventory seven days old. Its step obtains a fresh listing, since neither a
// refresh nor a live read can. Through a read-only server the note has no
// step.
func TestInventoryAgeOfABucketReadOnClient(t *testing.T) {
	for _, test := range []struct {
		name, bucket string
		readOnly     bool
		step         string
	}{
		{"a Bucket", "example-archive", false, "  to take an inventory: varve inventory create lake\n"},
		{"a directory bucket", "logs--use1-az4--x-s3", false, "  to import a fresh listing: varve inventory import lake LOCATION\n"},
		{"a Bucket, a read-only server", "example-archive", true, ""},
		{"a directory bucket, a read-only server", "logs--use1-az4--x-s3", true, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := directoryBucketReadRoutes()
			stored := &routes["GET /api/v1/storage/lake"][0]
			stored.body = strings.NewReplacer(`"reader":"server"`, `"reader":"client"`, "logs--use1-az4--x-s3", test.bucket).Replace(stored.body)
			routes["GET "+readRefreshDirectoryBucket+"/entries"] = []standInAnswer{ok(`{"items":[{"display_name":"a","kind":"object"}],"listing":{"source":"inventory",
				"inventory_id":"` + standInInventoryID + `","observed_at":"2026-12-01T09:04:00.000000000Z","current_through":"2026-12-01T09:04:00.000000000Z","coverage":"full"},"warnings":[]}`)}
			routes["GET /api/v1/record"] = []standInAnswer{ok(fmt.Sprintf(`{"server":{"read_only":%t}}`, test.readOnly))}
			server, _ := serveRoutes(t, routes)

			got := runAged(t, thisHost(), nil, server.URL, time.Date(2026, 12, 8, 9, 4, 0, 0, time.UTC), true, "ls", "lake:prefix/")
			if want := "note: the inventory is at least 7 days old\n" + test.step; got.exit != 0 || got.stderr != want {
				t.Errorf("exit %d, stderr %q, want %q", got.exit, got.stderr, want)
			}
		})
	}
}

// runAged runs du, patterns or ls once on the machine h with the clock at now,
// standard output and error on one terminal when sameTerminal, and the server
// reached through read when it is set, else at endpoint.
func runAged(t *testing.T, h host, read Connect, endpoint string, now time.Time, sameTerminal bool, args ...string) commandRun {
	t.Helper()
	var stdout, stderr bytes.Buffer
	h.now = func() time.Time { return now }
	h.env = func(key string) string {
		if key == "VARVE_ENDPOINT" {
			return endpoint
		}
		return ""
	}
	a := &app{
		host:       h,
		read:       read,
		screen:     screen{sameTerminal: sameTerminal},
		openBucket: clientRunners.OpenBucket,
		armPatch:   clientRunners.ArmPatch,
	}
	root := &cobra.Command{Use: "varve", SilenceErrors: true, SilenceUsage: true,
		PersistentPreRunE: func(command *cobra.Command, _ []string) error { return a.prepare(command) }}
	a.flags.add(root)
	root.AddCommand(a.newDu(), a.newSummary(), a.newLs())
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	exit := Run(t.Context(), root, args)

	return commandRun{stdout.String(), stderr.String(), exit}
}
