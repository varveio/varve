// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

const readRefreshDisk = "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0"

func readRefreshRoutes() map[string][]standInAnswer {
	const disk = `{"id":"fs_d6jc2s8fctc5g3p2m7g0","slug":"work","kind":"filesystem","live_listing":true,
		"inventory_id":"` + standInInventoryID + `","settings":{"path":"/mnt/work","machine_id":"mch_d6jc2rofctc5g3p2m7f0"}}`
	return map[string][]standInAnswer{
		"GET /api/v1/storage/work":                      {ok(disk)},
		"GET /api/v1/record":                            {ok(`{"own_machine":` + standInMachine + `}`)},
		"GET /api/v1/machines/mch_d6jc2rofctc5g3p2m7f0": {ok(standInMachine)},
		"GET /api/v1/inventories/" + standInInventoryID: {ok(`{"ownership":"managed","status":"completed","in_use":true}`)},
		"POST /api/v1/paths/query":                      {ok(`{"items":[]}`)},
	}
}

func TestReadRefreshRefusals(t *testing.T) {
	const refresh = "POST " + readRefreshDisk + "/path/refresh"
	const refreshWrite = refresh + `?path=data {"require_full":true}`
	for _, test := range []struct {
		name, command, target, step string
		flags                       []string
		storage, record             [2]string
		receipt                     standInAnswer
	}{
		{name: "no inventory", command: "du", step: "varve du --live work:data",
			storage: [2]string{`"` + standInInventoryID + `"`, "null"}},
		{name: "root", command: "du", target: "work:", step: "varve inventory create work"},
		{name: "duration limit", command: "ls", flags: []string{"--max-duration", "1s"},
			step: "varve ls --live --max-duration=1s work:data"},
		{name: "live listing off", command: "summary", step: "varve storage edit work --live-listing",
			storage: [2]string{`"live_listing":true`, `"live_listing":false`}},
		{name: "other machine", command: "du", step: "run varve du --live work:data on devbox",
			record: [2]string{standInMachine, "null"}},
		{name: "incomplete walk", command: "summary", step: "varve summary --live work:data",
			receipt: refusal(http.StatusUnprocessableEntity, "INCOMPLETE_COVERAGE", `{"truncated_count":1,"not_reached_count":0}`)},
		{name: "no inventory update", command: "du", step: "varve du --live work:data",
			receipt: ok(`{"source":"live","inventory_id":null}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := readRefreshRoutes()
			if test.storage[0] != "" {
				route := "GET /api/v1/storage/work"
				routes[route][0].body = strings.Replace(routes[route][0].body, test.storage[0], test.storage[1], 1)
			}
			if test.record[0] != "" {
				route := "GET /api/v1/record"
				routes[route][0].body = strings.Replace(routes[route][0].body, test.record[0], test.record[1], 1)
			}
			var writes []string
			if test.receipt.status != 0 {
				routes["GET "+readRefreshDisk+"/entries"] = []standInAnswer{ok(`{"items":[],"listing":{"source":"live"},"warnings":[]}`)}
				routes[refresh] = []standInAnswer{test.receipt}
				writes = append(writes, refreshWrite)
			}

			server, stand := serveRoutes(t, routes)
			target := test.target
			if target == "" {
				target = "work:data"
			}
			got := runAgainst(t, server, append([]string{test.command, target, "--refresh"}, test.flags...)...)
			if got.exit != 1 || got.stdout != "" || !strings.HasSuffix(got.stderr, test.step+"\n") {
				t.Fatalf("exit %d, stdout %q, stderr %q, want a refusal with %q", got.exit, got.stdout, got.stderr, test.step)
			}
			sameWrites(t, stand, writes...)
			for _, operation := range []string{"usage", "file-patterns", "entries"} {
				queries := stand.queries("GET " + readRefreshDisk + "/" + operation)
				if operation == "entries" && test.receipt.status != 0 {
					if len(queries) != 1 || queries[0] != "path=data&source=live&limit=1" {
						t.Errorf("entries requests = %v, want only the live pre-check", queries)
					}
				} else if len(queries) != 0 {
					t.Errorf("refusal made the follow-up %s read: %v", operation, queries)
				}
			}
		})
	}
}

const readRefreshDirectoryBucket = "/api/v1/storage/bk_d6jc2s8fctc5g3p2m7g0"

func directoryBucketReadRoutes() map[string][]standInAnswer {
	const bucket = `{"id":"bk_d6jc2s8fctc5g3p2m7g0","slug":"lake","kind":"bucket","protocol":"s3","live_listing":true,
		"inventory_id":"` + standInInventoryID + `","settings":{"bucket":"logs--use1-az4--x-s3","region":"us-east-1"}}`
	return map[string][]standInAnswer{
		"GET /api/v1/storage/lake":                      {ok(bucket)},
		"GET /api/v1/inventories/" + standInInventoryID: {ok(`{"ownership":"external","status":"completed"}`)},
		"POST /api/v1/paths/query":                      {ok(`{"items":[]}`)},
	}
}

func TestReadRefreshDirectoryBucketRefusal(t *testing.T) {
	for _, name := range []string{"du", "summary", "ls"} {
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

func TestInventoryAgeReports(t *testing.T) {
	const stamp = `"2026-12-01T09:04:00.000000000Z"`
	const measure = `{"file_count":0,"size_bytes":0,"allocated_bytes":0}`
	listed := time.Date(2026, 12, 1, 9, 4, 0, 0, time.UTC)
	for _, name := range []string{"du", "summary", "ls"} {
		for _, test := range []struct {
			label, format, wantAge, wantFlag string
			wait                             time.Duration
			terminal, imported               bool
		}{
			{"fresh", "table", "6d ago", "", 7*24*time.Hour - time.Nanosecond, true, false},
			{"threshold", "table", "7d ago", "--refresh", 7 * 24 * time.Hour, true, false},
			{"older imported", "table", "29d ago", "--live", 29 * 24 * time.Hour, true, true},
			{"older directory bucket import", "table", "7d ago", "", 7 * 24 * time.Hour, true, true},
			{"redirected", "table", "29d ago", "", 29 * 24 * time.Hour, false, false},
			{"json", "json", "", "", 29 * 24 * time.Hour, true, false},
			{"tsv", "tsv", "", "", 29 * 24 * time.Hour, true, false},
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
				routes["GET "+storagePath+"/file-patterns"] = []standInAnswer{ok(`{"storage_id":"fs_d6jc2s8fctc5g3p2m7g0","path":"data",` + base + `,"abstained":true,"rows":[],"subtree":` + measure + `,"direct":` + measure + `,"covered":` + measure + `,"outside":` + measure + `,"descriptors":` + measure + `}`)}
				// A folder or key prefix an inventory has holds a row.
				item := `{"display_name":"a","kind":"file"}`
				if directoryBucket {
					item = `{"display_name":"a","kind":"object"}`
				}
				routes["GET "+storagePath+"/entries"] = []standInAnswer{ok(`{"items":[` + item + `],"listing":{"source":"inventory",` + base + `},"warnings":[]}`)}
				if test.imported {
					routes["GET /api/v1/inventories/"+standInInventoryID] = []standInAnswer{ok(`{"ownership":"external","status":"completed"}`)}
				}

				server, _ := serveRoutes(t, routes)
				var stdout, stderr bytes.Buffer
				a := &app{
					now: func() time.Time { return listed.Add(test.wait) },
					env: func(key string) string {
						if key == "VARVE_ENDPOINT" {
							return server.URL
						}
						return ""
					},
					screen: screen{sameTerminal: test.terminal},
				}
				root := &cobra.Command{Use: "varve", SilenceErrors: true, SilenceUsage: true,
					PersistentPreRunE: func(command *cobra.Command, _ []string) error { return a.prepare(command) }}
				a.flags.add(root)
				root.AddCommand(a.newDu(), a.newSummary(), a.newLs())
				root.SetOut(&stdout)
				root.SetErr(&stderr)
				args := []string{name, target, "-o", test.format}
				if name == "du" {
					args = append(args, "-d", "0")
				}
				if exit := Run(t.Context(), root, args); exit != 0 {
					t.Fatalf("exit %d: %s", exit, &stderr)
				}

				if test.wantAge == "" {
					if strings.Contains(stdout.String(), "Inventory as of") || strings.Contains(stdout.String(), "ago") {
						t.Errorf("machine output contains inventory age: %s", &stdout)
					}
				} else if header := "Inventory as of 2026-12-01 09:04 UTC · " + test.wantAge + "\n"; !strings.HasPrefix(stdout.String(), header) {
					t.Errorf("stdout = %q, want first line %q", &stdout, header)
				}

				if directoryBucket {
					const want = "note: the inventory is at least 7 days old\n  to import a fresh listing: varve inventory import lake LOCATION\n"
					if stderr.String() != want {
						t.Errorf("stderr = %q, want %q", &stderr, want)
					}
				} else if test.wantFlag == "" {
					if stderr.Len() != 0 {
						t.Errorf("unexpected stderr: %s", &stderr)
					}
				} else {
					rerun := "varve " + name + " " + test.wantFlag
					if name == "du" {
						rerun += " --depth=0"
					}
					rerun += " --output=table work:data"
					if strings.Count(stderr.String(), "note: the inventory is at least 7 days old") != 1 ||
						!strings.HasSuffix(stderr.String(), rerun+"\n") {
						t.Errorf("stderr = %q, want one stale note with %q", &stderr, rerun)
					}
				}
				if test.label == "fresh" || test.label == "threshold" {
					t.Logf("stdout:\n%s stderr:\n%s", &stdout, &stderr)
				}
			})
		}
	}
}
