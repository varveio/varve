// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/fileuri"
)

func started(inventory string) string {
	return `{"created": true, "inventory": ` + inventory + `}`
}

func TestInventoryCreate(t *testing.T) {
	const createRoute = "POST /api/v1/storage/work/inventories"
	routes := func(end string) map[string][]standInAnswer {
		return map[string][]standInAnswer{
			createRoute:    {{201, started(standInRunning)}},
			inventoryRoute: {ok(end)},
			workByID:       {ok(standInWork)},
		}
	}

	t.Run("waited for and put in use", func(t *testing.T) {
		server, stand := serveRoutes(t, routes(standInInUse))
		runAgainst(t, server, "inventory", "create", "work").check(t, commandRun{
			stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, — on disk), in use\n",
			stderr: "note: work keeps this listing and the one it replaced, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve storage edit work --inventory-retention all\n",
		})
		sameWrites(t, stand, createRoute+" {}")
	})

	t.Run("retention and slug changed during the wait", func(t *testing.T) {
		replies := routes(standInInUse)
		replies[workByID] = append(replies[workByID], ok(strings.NewReplacer(
			`"two"`, `"latest"`, `"work"`, `"sample"`,
		).Replace(standInWork)))
		server, _ := serveRoutes(t, replies)
		runAgainst(t, server, "--endpoint", server.URL, "inventory", "create", "work").check(t, commandRun{
			stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, — on disk), in use\n",
			stderr: "note: sample keeps only this listing, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve --endpoint " + server.URL + " storage edit sample --inventory-retention all\n",
		})
	})

	t.Run("retention read times out after a successful wait", func(t *testing.T) {
		upstream, stand := serveRoutes(t, routes(standInInUse))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method+" "+r.URL.Path == workByID && len(stand.queries(workByID)) == 1 {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(6 * time.Second):
					t.Error("retention read was still waiting after six seconds")
				}
			}
			upstream.Config.Handler.ServeHTTP(w, r)
		}))
		defer server.Close()
		runAgainst(t, server, "inventory", "create", "work").check(t, commandRun{
			stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, — on disk), in use\n",
		})
	})

	for _, tc := range []struct {
		name, storage, inventory string
	}{
		{"all", strings.Replace(standInWork, `"two"`, `"all"`, 1), standInInUse},
		{"external", standInWork, strings.Replace(standInInUse, `"managed"`, `"external"`, 1)},
		{"prefix", standInWork, strings.Replace(standInInUse, `"in_use"`, `"scope_prefix":"runs/", "in_use"`, 1)},
	} {
		t.Run("no retention note for "+tc.name, func(t *testing.T) {
			replies := routes(tc.inventory)
			replies[createRoute] = []standInAnswer{{201, started(tc.inventory)}}
			replies[workByID] = []standInAnswer{ok(tc.storage)}
			server, _ := serveRoutes(t, replies)
			runAgainst(t, server, "inventory", "create", "work").check(t, commandRun{
				stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, — on disk), in use\n",
			})
		})
	}

	t.Run("a listing that failed", func(t *testing.T) {
		server, _ := serveRoutes(t, routes(standInFailedWork))
		runAgainst(t, server, "inventory", "create", "work").check(t, commandRun{
			stdout: "inv_d6jf8q0fctc5g3p2m7k0 failed\n",
			stderr: "error: the listing of work failed: the disk went away\n",
			exit:   1,
		})
	})

	t.Run("completed and not put in use", func(t *testing.T) {
		server, _ := serveRoutes(t, routes(standInNotUsed))
		runAgainst(t, server, "inventory", "create", "work").check(t, commandRun{
			stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (at least 310 files, — on disk)\n",
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 was not put in use: another inventory was put in use first\n",
			exit:   1,
		})
	})

	t.Run("--no-wait --anonymous", func(t *testing.T) {
		server, stand := serveRoutes(t, routes(standInInUse))
		runAgainst(t, server, "inventory", "create", "work", "--anonymous", "--no-wait").check(t, commandRun{
			stdout: "inv_d6jf8q0fctc5g3p2m7k0 running\n",
		})
		sameWrites(t, stand, createRoute+` {"anonymous":true}`)
		if got := stand.queries(inventoryRoute); len(got) != 0 {
			t.Errorf("--no-wait asked getInventory %d times", len(got))
		}
	})

	t.Run("JSON, waited for", func(t *testing.T) {
		server, _ := serveRoutes(t, routes(standInFailedWork))
		got := runAgainst(t, server, "inventory", "create", "work", "-o", "json")
		var answer struct {
			Created   bool `json:"created"`
			Inventory struct {
				Status string `json:"status"`
			} `json:"inventory"`
		}
		if err := json.Unmarshal([]byte(got.stdout), &answer); err != nil || !answer.Created || answer.Inventory.Status != "failed" {
			t.Errorf("stdout = %q, want the answer with the inventory failed", got.stdout)
		}
		if got.exit != 1 || got.stderr != "" {
			t.Errorf("exit %d, stderr %q; want 1 and nothing", got.exit, got.stderr)
		}
	})
}

func TestInventoryCreateRefusesUnknownPrefixFlag(t *testing.T) {
	server, stand := serveRoutes(t, nil)
	runAgainst(t, server, "inventory", "create", "work", "--prefix", "data").check(t, commandRun{
		stderr: "error: unknown flag --prefix\n  see: varve inventory create --help\n",
		exit:   2,
	})
	if writes := stand.writes(); len(writes) != 0 {
		t.Errorf("unexpected requests: %v", writes)
	}
}

const externalInventoryReceipt = "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk)\n" +
	"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
	"Storage:    fs_d6jc2s8fctc5g3p2m7g0\n" +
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

func TestInventoryImport(t *testing.T) {
	const importRoute = "POST /api/v1/storage/work/inventories/import"
	external := strings.Replace(standInExternal, `"result": {`, `"created_at": "2026-11-19T14:00:00Z", "result": {"listing_started_at": "2026-11-19T12:00:00Z", "listing_finished_at": "2026-11-19T13:00:00Z",`, 1)

	t.Run("a path, made absolute, with --no-use and --expected-digest", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{importRoute: {{201, started(external)}}})
		runAgainst(t, server, "inventory", "import", "work", "listings/work", "--no-use", "--expected-digest", "sha256:9b").check(t, commandRun{
			stdout: externalInventoryReceipt,
		})

		directory, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		location, _ := json.Marshal(filepath.Join(directory, "listings/work"))
		sameWrites(t, stand, importRoute+` {"expected_manifest_digest":"sha256:9b","location":`+string(location)+`,"use":false}`)
	})

	t.Run("a file:// URI is its absolute path", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{importRoute: {{201, started(standInExternal)}}})
		root := filepath.Join(t.TempDir(), "listings")
		runAgainst(t, server, "inventory", "import", "work", fileuri.FromPath(root)+"/../listings")
		location, _ := json.Marshal(root)
		sameWrites(t, stand, importRoute+` {"location":`+string(location)+`}`)
	})

	t.Run("an az:// prefix is sent as typed", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{importRoute: {{201, started(external)}}})
		runAgainst(t, server, "inventory", "import", "work", "az://acct/listings/").check(t, commandRun{
			stdout: externalInventoryReceipt,
		})
		sameWrites(t, stand, importRoute+` {"location":"az://acct/listings/"}`)
	})

	t.Run("a refusal of an az:// location is the server's", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{importRoute: {refusal(400, "INVALID_REQUEST", `{"field": "location"}`)}})
		runAgainst(t, server, "inventory", "import", "work", "az://acct/listings/").check(t, commandRun{
			stderr: "error: the server's own words\n",
			exit:   1,
		})
	})

	t.Run("another refusal of the location is the server's", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{importRoute: {refusal(400, "INVALID_REQUEST", `{"field": "location"}`)}})
		runAgainst(t, server, "inventory", "import", "work", "s3://example-inventories/work/").check(t, commandRun{
			stderr: "error: the server's own words\n",
			exit:   1,
		})
	})

	t.Run("a scoped import beside a whole listing", func(t *testing.T) {
		scoped := strings.Replace(external, `"in_use": false`, `"in_use": false, "scope_prefix": "lab"`, 1)
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			importRoute: {{201, started(scoped)}},
			workByID:    {ok(standInWork)},
		})
		got := runAgainst(t, server, "inventory", "import", "work", "/listings/work")
		want := "note: " + standInInventoryID + " was not put in use: work has a listing of the whole storage in use\n" +
			"  to browse it: varve inventory use " + standInInventoryID + "\n"
		if got.exit != 0 || got.stderr != want {
			t.Fatalf("scoped import: exit %d, stderr %q, want exit 0 and %q", got.exit, got.stderr, want)
		}
		if first, _, _ := strings.Cut(got.stdout, "\n"); !strings.HasSuffix(first, ", of work:lab") {
			t.Errorf("scoped import first line = %q, want suffix %q", first, ", of work:lab")
		}
	})

	t.Run("not put in use although asked", func(t *testing.T) {
		notUsed := strings.Replace(standInNotUsed, `"ownership": "managed"`, `"ownership": "external"`, 1)
		notUsed = strings.Replace(notUsed, `"result": {`, `"created_at": "2026-11-20T16:00:00Z", "result": {"listing_started_at": "2026-11-20T14:00:00Z", "listing_finished_at": "2026-11-20T15:00:00Z",`, 1)
		server, _ := serveRoutes(t, map[string][]standInAnswer{importRoute: {{201, started(notUsed)}}})
		runAgainst(t, server, "inventory", "import", "work", "s3://example-inventories/work/").check(t, commandRun{
			stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (at least 310 files, — on disk)\n" +
				"ID:                  inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Storage:             fs_d6jc2s8fctc5g3p2m7g0\n" +
				"Ownership:           external\n" +
				"Status:              completed\n" +
				"In use:              no\n" +
				"Location:            \n" +
				"Created:             2026-11-20 16:00 UTC\n" +
				"Coverage:            truncated\n" +
				"Files:               at least 310\n" +
				"On disk:             —\n" +
				"Size:                4.0 KiB\n" +
				"Listed:              2026-11-20 14:00 UTC to 2026-11-20 15:00 UTC\n" +
				"Not in use because:  another inventory was put in use first\n",
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 was not put in use: another inventory was put in use first\n",
			exit:   1,
		})

		got := runAgainst(t, server, "inventory", "import", "work", "s3://example-inventories/work/", "-o", "json")
		if got.exit != 1 || got.stderr != "" || !sameJSON(t, got.stdout, started(notUsed)) {
			t.Errorf("JSON: exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
		}
	})
}

func TestInventoryResume(t *testing.T) {
	const resumeRoute = "POST /api/v1/inventories/" + standInInventoryID + "/resume"
	pending := strings.Replace(standInRunning, `"running"`, `"pending"`, 1)

	t.Run("waited for and put in use", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{resumeRoute: {ok(changedInventory(pending, true))}, inventoryRoute: {ok(standInInUse)}, workByID: {ok(standInWork)}})
		runAgainst(t, server, "inventory", "resume", standInInventoryID).check(t, commandRun{
			stdout: "Resumed " + standInInventoryID + "\n" +
				standInInventoryID + " completed (48,210 files, — on disk), in use\n",
		})
		sameWrites(t, stand, resumeRoute)
	})

	t.Run("--no-wait, JSON", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{resumeRoute: {ok(changedInventory(pending, true))}})
		got := runAgainst(t, server, "inventory", "resume", standInInventoryID, "--no-wait", "-o", "json")
		if got.exit != 0 || got.stderr != "" || !sameJSON(t, got.stdout, changedInventory(pending, true)) {
			t.Errorf("exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
		}
	})

	// The inventory was begun with credentials and its Bucket, at an http
	// endpoint, recorded anonymous since: the resume lists in the mode the
	// inventory records, with credentials, so the note is printed.
	t.Run("credentialed, of a Bucket made anonymous since", func(t *testing.T) {
		const (
			resumed = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "ownership": "managed", "status": "pending", "anonymous": false, "in_use": false, "progress": null, "result": null, "error": null, "use_error": null}`
			bucket  = `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket", "protocol": "s3", "anonymous": true, "settings": {"bucket": "archive", "region": "us-east-1", "endpoint_url": "http://minio.lab.example:9000", "path_style": true, "profile": null}}`
		)
		server, _ := serveRoutes(t, map[string][]standInAnswer{resumeRoute: {ok(changedInventory(resumed, true))}, "GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg": {ok(bucket)}})
		runAgainst(t, server, "inventory", "resume", standInInventoryID, "--no-wait").check(t, commandRun{
			stdout: "Resumed " + standInInventoryID + "\n" + standInInventoryID + " pending\n",
			stderr: "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n  endpoint: http://minio.lab.example:9000\n",
		})

		got := runAgainst(t, server, "inventory", "resume", standInInventoryID, "--no-wait", "-o", "json")
		if got.exit != 0 || got.stderr != "" {
			t.Errorf("JSON: exit %d, stderr %q", got.exit, got.stderr)
		}
	})

	t.Run("not resumable", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			resumeRoute:    {refusal(409, "INVENTORY_NOT_RESUMABLE", `{"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "completed", "reason": "status"}`)},
			inventoryRoute: {ok(standInInUse)},
			workByID:       {ok(standInWork)},
		})
		runAgainst(t, server, "inventory", "resume", standInInventoryID).check(t, commandRun{
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be resumed: it is completed\n  to list the storage anew: varve inventory create work\n",
			exit:   1,
		})

		got := runAgainst(t, server, "inventory", "resume", standInInventoryID, "-o", "json")
		if got.exit != 1 || got.stdout != "" || !strings.Contains(got.stderr, `"INVENTORY_NOT_RESUMABLE"`) {
			t.Errorf("JSON: exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
		}
	})
}

func changedInventory(inventory string, changed bool) string {
	return fmt.Sprintf(`{"inventory":%s,"changed":%t}`, inventory, changed)
}
