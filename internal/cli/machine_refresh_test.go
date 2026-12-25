// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	refreshMachineRoute = "POST /api/v1/machines/mch_d6jc2rofctc5g3p2m7f0/refresh"
	machineRefreshItems = `{"machine_id": "mch_d6jc2rofctc5g3p2m7f0", "items": [` +
		`{"slug": "media", "storage_id": "fs_d6jc2t0fctc5g3p2m7h0", "created": false, "inventory": null, "error": {"code": "STORAGE_UNREACHABLE", "message": "media is not mounted", "details": {"reason": "not_a_mount", "storage_id": "fs_d6jc2t0fctc5g3p2m7h0"}, "request_id": null}},` +
		`{"slug": "work", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "created": true, "inventory": ` + standInRunning + `, "error": null}]}`
)

// TestMachineRefresh runs machine refresh against a stand-in server that
// answers refreshMachine 202 and getInventory with the listing's end, and
// checks each stream, the exit code and the request sent. refreshMachine
// answers 501 on the server today, so no test goes through the production
// constructor yet.
func TestMachineRefresh(t *testing.T) {
	routes := func(work ...standInAnswer) map[string][]standInAnswer {
		return map[string][]standInAnswer{
			"GET /api/v1/record":                            {ok(`{"own_machine": ` + standInMachine + `}`)},
			"POST /api/v1/machines/devbox/refresh":          {{202, machineRefreshItems}},
			refreshMachineRoute:                             {{202, machineRefreshItems}},
			"GET /api/v1/storage/fs_d6jc2t0fctc5g3p2m7h0":   {ok(`{"id": "fs_d6jc2t0fctc5g3p2m7h0", "slug": "media", "kind": "filesystem", "filesystem": {"path": "/mnt/media"}}`)},
			"GET /api/v1/inventories/" + standInInventoryID: work,
		}
	}

	t.Run("waited for: one put in use, one that could not start", func(t *testing.T) {
		server, stand := serveRoutes(t, routes(ok(standInCompleted)))
		runAgainst(t, server, "machine", "refresh").check(t, commandRun{
			stdout: "media: error: media cannot be reached: nothing is mounted at its path\n" +
				"work: inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, 1.2 TiB on disk), in use\n",
			exit: 1,
		})
		sameWrites(t, stand, refreshMachineRoute)
	})

	t.Run("waited for: a listing not put in use, the one item", func(t *testing.T) {
		const workAlone = `{"machine_id": "mch_d6jc2rofctc5g3p2m7f0", "items": [` +
			`{"slug": "work", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "created": true, "inventory": ` + standInRunning + `, "error": null}]}`
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/machines/devbox/refresh":          {{202, workAlone}},
			"GET /api/v1/inventories/" + standInInventoryID: {ok(standInRunning), ok(standInNotUsed)},
		})
		runAgainst(t, server, "machine", "refresh", "devbox").check(t, commandRun{
			stdout: "work: inv_d6jf8q0fctc5g3p2m7k0 completed (at least 310 files, — on disk)\n",
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 was not put in use: another inventory was put in use first\n",
			exit:   1,
		})
		sameWrites(t, stand, "POST /api/v1/machines/devbox/refresh")
	})

	t.Run("--no-wait", func(t *testing.T) {
		server, stand := serveRoutes(t, routes())
		runAgainst(t, server, "machine", "refresh", "--no-wait").check(t, commandRun{
			stdout: "media: error: media cannot be reached: nothing is mounted at its path\n" +
				"work: inv_d6jf8q0fctc5g3p2m7k0 running\n",
			exit: 1,
		})
		if got := stand.queries("GET /api/v1/inventories/" + standInInventoryID); len(got) != 0 {
			t.Errorf("--no-wait asked getInventory %d times", len(got))
		}
	})

	t.Run("a machine without Filesystems", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/record": {ok(`{"own_machine": ` + standInMachine + `}`)},
			refreshMachineRoute:  {{202, `{"machine_id": "mch_d6jc2rofctc5g3p2m7f0", "items": []}`}},
		})
		runAgainst(t, server, "machine", "refresh").check(t, commandRun{stderr: "note: devbox has no Filesystems\n"})
	})

	t.Run("JSON, waited for", func(t *testing.T) {
		server, _ := serveRoutes(t, routes(ok(standInCompleted)))
		got := runAgainst(t, server, "machine", "refresh", "-o", "json")
		var answer struct {
			Items []struct {
				Inventory *struct {
					Status string `json:"status"`
				} `json:"inventory"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(got.stdout), &answer); err != nil || len(answer.Items) != 2 || answer.Items[1].Inventory.Status != "completed" {
			t.Errorf("stdout = %q, want the answer with the inventory completed", got.stdout)
		}
		if got.exit != 1 || got.stderr != "" {
			t.Errorf("exit %d, stderr %q; want 1 and nothing", got.exit, got.stderr)
		}
	})

	t.Run("--no-wait without a server", func(t *testing.T) {
		stdout, stderr, exit := runCommand(t, []string{"machine", "refresh", "--no-wait"})
		commandRun{stdout, stderr, exit}.check(t, commandRun{
			stderr: "error: --no-wait needs a server (--endpoint)\n  see: varve machine refresh --help\n",
			exit:   2,
		})
	})

	t.Run("TSV", func(t *testing.T) {
		const inventoryRead = "GET /api/v1/inventories/" + standInInventoryID
		const location = "/runs/inventories/fs_d6jc2s8fctc5g3p2m7g0/" + standInInventoryID
		const completed = `{"id":"` + standInInventoryID + `","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","status":"completed","origin":"server","files_kept":"in_record","refreshable":true,"scope_prefix":null,"location":"` + location + `","created_at":"2026-11-19T14:00:00Z","finished_at":"2026-11-19T14:01:00Z","in_use":true,"result":{"coverage":"full","file_count":3,"size_bytes":12,"allocated_bytes":null,"unsized_files":0,"listing_started_at":"2026-11-19T14:00:01Z","listing_finished_at":"2026-11-19T14:00:59Z","manifest_digest":"sha256:41c7d09e2b6a5f8830e1c4b7a9d2f6053b8e7c1a4d0f9e2b6c5a8371d4e0f9b6","artifact_state":"available"}}`
		const row = standInInventoryID + "\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\tcompleted\tserver\ttrue\t3\t12\t2026-11-19T14:01:00.000000000Z\tfull\t2026-11-19T14:00:00.000000000Z\t" + location + "\t0\t0\n"
		const workRead = "GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0"
		items := strings.Replace(machineRefreshItems, `"slug": "work"`, `"slug": null`, 1)

		for _, tc := range []struct {
			name   string
			flag   []string
			header string
		}{
			{name: "with header", header: inventoryListTSVHeader},
			{name: "without header", flag: []string{"--no-header"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				const refresh = "POST /api/v1/machines/devbox/refresh"
				server, stand := serveRoutes(t, map[string][]standInAnswer{
					refresh:       {{202, items}},
					inventoryRead: {ok(completed)},
					"GET /api/v1/storage/fs_d6jc2t0fctc5g3p2m7h0": {ok(`{"id":"fs_d6jc2t0fctc5g3p2m7h0","slug":"media","kind":"filesystem","filesystem":{"path":"/mnt/media"}}`)},
				})

				args := append([]string{"machine", "refresh", "devbox", "-o", "tsv"}, tc.flag...)
				runAgainst(t, server, args...).check(t, commandRun{
					stdout: tc.header + row,
					stderr: "error: media cannot be reached: nothing is mounted at its path\n",
					exit:   1,
				})
				sameWrites(t, stand, refresh)
				if got := len(stand.queries(inventoryRead)); got != 1 {
					t.Errorf("getInventory requests = %d, want 1 during the wait", got)
				}
				if got := len(stand.queries(workRead)); got != 0 {
					t.Errorf("storage reads for the inventory row = %d, want 0", got)
				}
			})
		}

	})
}
