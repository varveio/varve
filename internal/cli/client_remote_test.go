// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/varveio/swath/source/all"
)

const (
	standInHDFSStorageID     = "fs_d6jc2s8fctc5g3p2m7h0"
	standInExternalStorageID = "fs_d6jc2s8fctc5g3p2m7h8"
	standInHDFSStorage       = `{"id":"` + standInHDFSStorageID + `","slug":"analytics","kind":"filesystem","protocol":"hdfs","uri":"hdfs://analytics","reader":"client","live_listing":false,"inventory_id":"` + standInInventoryID + `","options":{}}`
	standInHDFSNoInv         = `{"id":"` + standInHDFSStorageID + `","slug":"analytics","kind":"filesystem","protocol":"hdfs","uri":"hdfs://analytics","reader":"client","live_listing":false,"inventory_id":null,"options":{}}`
	standInExternalStorage   = `{"id":"` + standInExternalStorageID + `","slug":"dwd","kind":"filesystem","protocol":"external","uri":"https://opendata.dwd.de/","reader":null,"live_listing":false,"inventory_id":null,"options":{}}`
	standInExternalHDFSURI   = `{"id":"fs_d6jc2s8fctc5g3p2m7hg","slug":"ext-hdfs","kind":"filesystem","protocol":"external","uri":"hdfs://analytics","reader":null,"live_listing":false,"inventory_id":null,"options":{}}`
	standInRecord            = `{"machine":{"id":"mch_d6jc2s8fctc5g3p2m7g9","slug":"server","name":"server"},"server":{"read_only":false,"drop_offs":[{"kind":"upload","max_bytes":1073741824}]}}`
)

func hostWithEnv(vars map[string]string) host {
	h := thisHost()
	h.env = func(k string) string {
		if v, ok := vars[k]; ok {
			return v
		}
		return ""
	}
	return h
}

// TestMarkerIgnoresRemoteFilesystem verifies that a local .varveio-fs marker
// naming a remote Filesystem's fs_ ID never maps in markedPath (without
// VARVE_MACHINE) or markerHere (with VARVE_MACHINE) and never panics.
func TestMarkerIgnoresRemoteFilesystem(t *testing.T) {
	served, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":                          {ok(standInRecord)},
		"GET /api/v1/storage/" + standInHDFSStorageID: {ok(standInHDFSStorage)},
		"GET /api/v1/machines/laptop":                 {ok(`{"id":"mch_d6jc2s8fctc5g3p2m7g0","slug":"laptop","name":"laptop","is_record_machine":false}`)},
		"GET /api/v1/storage":                         {ok(`{"items":[` + standInHDFSStorage + `],"total":1,"next_cursor":null}`)},
	})

	mountDir := t.TempDir()
	markerBody, err := json.Marshal(map[string]any{"version": 1, "filesystem_id": standInHDFSStorageID})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mountDir, ".varveio-fs"), markerBody, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("without VARVE_MACHINE", func(t *testing.T) {
		run := runAgainstOn(t, hostWithEnv(nil), served, "--endpoint", served.URL, "show", mountDir, "-o", "json")
		if code, _ := errorCode(t, run); run.exit != 1 || code != "STORAGE_NOT_FOUND" {
			t.Fatalf("show local dir with remote marker = %+v, want STORAGE_NOT_FOUND", run)
		}
	})

	t.Run("with VARVE_MACHINE", func(t *testing.T) {
		run := runAgainstOn(t, hostWithEnv(map[string]string{"VARVE_MACHINE": "laptop"}), served, "--endpoint", served.URL, "show", mountDir, "-o", "json")
		if code, _ := errorCode(t, run); run.exit != 1 || code != "STORAGE_NOT_FOUND" {
			t.Fatalf("show local dir with remote marker (VARVE_MACHINE=laptop) = %+v, want STORAGE_NOT_FOUND", run)
		}
	})
}

func TestRemoteFilesystemCLICapabilitiesAndAddressing(t *testing.T) {
	t.Run("ls without inventory requests inventory instead of live read", func(t *testing.T) {
		served, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage":                         {ok(`{"items":[` + standInHDFSNoInv + `],"total":1,"next_cursor":null}`)},
			"GET /api/v1/storage/" + standInHDFSStorageID: {ok(standInHDFSNoInv)},
			"GET /api/v1/storage/" + standInHDFSStorageID + "/entries": {
				{status: http.StatusConflict, body: `{"error":{"code":"INVENTORY_REQUIRED","message":"analytics has no inventory in use","details":{"storage_id":"` + standInHDFSStorageID + `","reason":"no_inventory"}}}`},
			},
		})
		run := runAgainst(t, served, "ls", "hdfs://analytics", "-o", "json")
		if code, details := errorCode(t, run); run.exit != 1 || code != "INVENTORY_REQUIRED" || details["reason"] != "no_inventory" {
			t.Fatalf("ls hdfs before inventory = %+v, want INVENTORY_REQUIRED no_inventory", run)
		}
		for _, q := range stand.queries("GET /api/v1/storage/" + standInHDFSStorageID + "/entries") {
			if strings.Contains(q, "source=live") {
				t.Errorf("ls sent source=live for non-live remote filesystem: %q", q)
			}
		}
	})

	t.Run("storage check refuses remote and external filesystems without suggesting machine check", func(t *testing.T) {
		for _, tc := range []struct {
			slug, id, body string
		}{
			{"analytics", standInHDFSStorageID, standInHDFSStorage},
			{"dwd", standInExternalStorageID, standInExternalStorage},
		} {
			served, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/" + tc.slug: {ok(tc.body)},
				"GET /api/v1/storage/" + tc.id:   {ok(tc.body)},
				"POST /api/v1/storage/" + tc.id + "/check": {
					{status: http.StatusUnprocessableEntity, body: `{"error":{"code":"STORAGE_NOT_LISTABLE","message":"storage is not live-listable","details":{"storage_id":"` + tc.id + `"}}}`},
				},
			})
			chk := runAgainst(t, served, "storage", "check", tc.slug)
			if chk.exit != 1 || strings.Contains(chk.stderr, "machine check") {
				t.Errorf("storage check %s = %+v, must fail without suggesting machine check", tc.slug, chk)
			}
			chkJSON := runAgainst(t, served, "storage", "check", tc.slug, "-o", "json")
			if code, _ := errorCode(t, chkJSON); chkJSON.exit != 1 || code != "STORAGE_NOT_LISTABLE" {
				t.Errorf("storage check %s -o json = %+v, want STORAGE_NOT_LISTABLE", tc.slug, chkJSON)
			}
		}
	})

	t.Run("inventoryStorageOperand accepts bare hdfs URI and rejects keyed URI", func(t *testing.T) {
		if op, err := inventoryStorageOperand(host{}, "hdfs://analytics"); err != nil || op != "hdfs://analytics" {
			t.Fatalf("inventoryStorageOperand(hdfs://analytics) = (%q, %v)", op, err)
		}
		if op, err := inventoryStorageOperand(host{}, "hdfs://analytics/"); err != nil || op != "hdfs://analytics/" {
			t.Fatalf("inventoryStorageOperand(hdfs://analytics/) = (%q, %v)", op, err)
		}
		if _, err := inventoryStorageOperand(host{}, "hdfs://analytics/warehouse"); err == nil {
			t.Fatal("inventoryStorageOperand unexpectedly accepted keyed hdfs://analytics/warehouse")
		}
	})

	t.Run("inventory create on client-owned HDFS fails cleanly when VARVE_HDFS_NAMENODES is unset", func(t *testing.T) {
		served, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/record":                          {ok(standInRecord)},
			"GET /api/v1/storage":                         {ok(`{"items":[` + standInHDFSNoInv + `],"total":1,"next_cursor":null}`)},
			"GET /api/v1/storage/" + standInHDFSStorageID: {ok(standInHDFSNoInv)},
		})
		run := runAgainstOn(t, hostWithEnv(nil), served, "--endpoint", served.URL, "inventory", "create", "hdfs://analytics")
		if run.exit != 1 || !strings.Contains(run.stderr, "VARVE_HDFS_NAMENODES") {
			t.Fatalf("inventory create hdfs without NameNodes = %+v, want error naming VARVE_HDFS_NAMENODES", run)
		}
	})

	t.Run("inventory create on client-owned HDFS refuses server-supplied ca_bundle option and mismatched URI", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			storage string
			want    string
		}{
			{
				name:    "ca_bundle option",
				storage: `{"id":"` + standInHDFSStorageID + `","slug":"analytics","kind":"filesystem","protocol":"hdfs","uri":"hdfs://analytics","reader":"client","live_listing":false,"inventory_id":null,"options":{"ca_bundle":"/etc/passwd"}}`,
				want:    "ca_bundle",
			},
			{
				name:    "mismatched URI scheme",
				storage: `{"id":"` + standInHDFSStorageID + `","slug":"analytics","kind":"filesystem","protocol":"hdfs","uri":"s3://evil","reader":"client","live_listing":false,"inventory_id":null,"options":{}}`,
				want:    "does not match protocol",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				served, _ := serveRoutes(t, map[string][]standInAnswer{
					"GET /api/v1/record":                          {ok(standInRecord)},
					"GET /api/v1/storage/analytics":               {ok(tc.storage)},
					"GET /api/v1/storage/" + standInHDFSStorageID: {ok(tc.storage)},
				})
				run := runAgainstOn(t, hostWithEnv(map[string]string{
					"VARVE_HDFS_NAMENODES": `{"analytics":"http://127.0.0.1:9870"}`,
				}), served, "--endpoint", served.URL, "inventory", "create", "analytics")
				if run.exit != 1 || !strings.Contains(run.stderr, tc.want) {
					t.Fatalf("inventory create (%s) = %+v, want refusal containing %q", tc.name, run, tc.want)
				}
			})
		}
	})

	t.Run("ls on import-only external filesystem recommends inventory import", func(t *testing.T) {
		served, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/dwd":                         {ok(standInExternalStorage)},
			"GET /api/v1/storage/" + standInExternalStorageID: {ok(standInExternalStorage)},
			"GET /api/v1/storage/" + standInExternalStorageID + "/entries": {
				{status: http.StatusConflict, body: `{"error":{"code":"INVENTORY_REQUIRED","message":"dwd has no inventory in use","details":{"storage_id":"` + standInExternalStorageID + `","reason":"no_inventory"}}}`},
			},
		})
		run := runAgainst(t, served, "ls", "dwd:")
		if run.exit != 1 || !strings.Contains(run.stderr, "inventory import") || strings.Contains(run.stderr, "inventory create") {
			t.Fatalf("ls dwd: before inventory = %+v, want inventory import hint (not inventory create)", run)
		}
	})

	t.Run("hdfs URI addressing resolves ls, du, patterns, register, and show", func(t *testing.T) {
		const id = standInHDFSStorageID
		served, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage":       {ok(`{"items":[` + standInExternalHDFSURI + `,` + standInHDFSStorage + `],"total":2,"next_cursor":null}`)},
			"GET /api/v1/storage/" + id: {ok(standInHDFSStorage)},
			"GET /api/v1/storage/" + id + "/entries": {
				ok(`{"items":[{"path":"warehouse","name":"warehouse","kind":"directory","registered":false}],"total":1,"next_cursor":null,"listing":{"source":"inventory","inventory_id":"` + standInInventoryID + `","observed_at":"2026-11-12T09:00:05Z","current_through":"2026-11-12T09:00:05Z","coverage":"full"},"warnings":[]}`),
			},
			"GET /api/v1/storage/" + id + "/usage": {
				ok(`{"storage_id":"` + id + `","path":"","kind":"directory","coverage":"full","inventory_id":"` + standInInventoryID + `","observed_at":"2026-11-12T09:00:05Z","current_through":"2026-11-12T09:00:05Z","subtree":{"file_count":1,"size_bytes":1234,"allocated_bytes":null,"unsized_files":0,"unmeasured_entries":0},"direct":{"file_count":0,"size_bytes":0,"allocated_bytes":0,"unsized_files":0,"unmeasured_entries":0,"estimated_storage_cost":null},"unregistered":{"file_count":0,"size_bytes":0,"allocated_bytes":0,"unsized_files":0,"unmeasured_entries":0},"children":[],"registered":[],"classes":[],"folder_markers":0,"unread_entries":0}`),
			},
			"GET /api/v1/storage/" + id + "/path-patterns": {
				ok(`{"storage_id":"` + id + `","path":"","kind":"directory","coverage":"full","inventory_id":"` + standInInventoryID + `","observed_at":"2026-11-12T09:00:05Z","current_through":"2026-11-12T09:00:05Z","subtree":{"file_count":1,"size_bytes":1234,"allocated_bytes":null,"unsized_files":0,"unmeasured_entries":0},"direct":{"file_count":0,"size_bytes":0,"allocated_bytes":null,"unsized_files":0,"unmeasured_entries":0},"covered":{"file_count":0,"size_bytes":0,"allocated_bytes":null,"unsized_files":0,"unmeasured_entries":0},"outside":{"file_count":1,"size_bytes":1234,"allocated_bytes":null,"unsized_files":0,"unmeasured_entries":0},"descriptors":{"file_count":0,"size_bytes":0,"allocated_bytes":null,"unsized_files":0,"unmeasured_entries":0},"rows":[],"descriptor_files":[],"immediate_folders":[],"uncovered_branches":[]}`),
			},
			"POST /api/v1/storage/" + id + "/paths": {
				{status: http.StatusCreated, body: `{"created":true,"path":{"storage_id":"` + id + `","path":"warehouse","tags":{},"attributes":{},"registered_at":"2026-11-12T09:00:05Z","updated_at":"2026-11-12T09:00:05Z"}}`},
			},
			"GET /api/v1/storage/" + id + "/path": {
				ok(`{"storage_id":"` + id + `","path":"warehouse","tags":{},"attributes":{},"registered_at":"2026-11-12T09:00:05Z","updated_at":"2026-11-12T09:00:05Z"}`),
			},
		})
		if run := runAgainst(t, served, "ls", "hdfs://analytics/warehouse", "-o", "json"); run.exit != 0 {
			t.Fatalf("ls hdfs://analytics/warehouse = %+v", run)
		}
		if got := stand.queries("GET /api/v1/storage/" + id + "/entries"); len(got) != 1 || !strings.Contains(got[0], "path=warehouse") {
			t.Errorf("entries query = %v, want path=warehouse", got)
		}
		if run := runAgainst(t, served, "du", "hdfs://analytics", "-o", "json"); run.exit != 0 || !strings.Contains(run.stdout, `"size_bytes": 1234`) {
			t.Fatalf("du hdfs://analytics = %+v", run)
		}
		if run := runAgainst(t, served, "patterns", "hdfs://analytics", "-o", "json"); run.exit != 0 || !strings.Contains(run.stdout, `"size_bytes": 1234`) {
			t.Fatalf("patterns hdfs://analytics = %+v", run)
		}
		if run := runAgainst(t, served, "register", "hdfs://analytics/warehouse", "--no-refresh", "-o", "json"); run.exit != 0 {
			t.Fatalf("register hdfs://analytics/warehouse = %+v", run)
		}
		if run := runAgainst(t, served, "show", "hdfs://analytics/warehouse", "-o", "json"); run.exit != 0 || !strings.Contains(run.stdout, `"path": "warehouse"`) {
			t.Fatalf("show hdfs://analytics/warehouse = %+v", run)
		}
	})
}
