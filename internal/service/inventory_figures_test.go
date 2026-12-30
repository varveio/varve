// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
)

// inventory analyze over the API stores own totals, class rows and a
// profile for the root and every registered path of a Bucket, from its
// inventory in use, and stamps the handle with what it counted; the own
// totals add up to the inventory's totals, each registered path's
// profile holds its whole subtree, and a path holding nothing has a
// measured zero.
func TestAnalyzeInventoryStoresEveryPath(t *testing.T) {
	record := newWiredRecord(t)
	bucket := record.AddGCSBucket(t, "fixture-gcs")
	for _, path := range []string{"a/", "a/c/", "a/b", "bulk/", "deep/one/", "missing/"} {
		status, body := record.Call(t, http.MethodPost, "/api/v1/storage/"+bucket+"/paths", fmt.Sprintf(`{"path":%q,"refresh":false}`, path))
		if status != http.StatusCreated {
			t.Fatalf("registerPath %s = %d %v", path, status, body)
		}
	}
	location := swathtest.GCSListing(t)
	if status, body := record.Importing(t, bucket, map[string]any{"location": location}); status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, body)
	}

	// deep/, above deep/one/, stays unregistered: the paths are those registered.
	status, build := record.Call(t, http.MethodPost, "/api/v1/storage/"+bucket+"/inventories/analyze", `{"register_parents": false}`)
	if status != http.StatusOK {
		t.Fatalf("analyzeInventory = %d %v", status, build)
	}
	expected := swathtest.LoadExpectation(t, swathtest.GCSObjects)
	if build["path_count"] != float64(7) || build["file_count"] != float64(expected.Rows) || build["size_bytes"] != float64(expected.Bytes) ||
		build["coverage"] != "full" || build["capped_path_count"] != float64(0) || build["manifest_digest"] != manifestDigest(t, location) {
		t.Fatalf("analyzeInventory = %v", build)
	}

	db, err := sql.Open("sqlite", "file:"+record.home.DatabasePath()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	own := map[string][2]int64{}
	rows, err := db.Query("SELECT path, own_file_count, own_size_bytes FROM paths WHERE own_file_count IS NOT NULL")
	if err != nil {
		t.Fatal(err)
	}
	var files, bytes int64
	for rows.Next() {
		var path string
		var figure [2]int64
		if err := rows.Scan(&path, &figure[0], &figure[1]); err != nil {
			t.Fatal(err)
		}
		own[path] = figure
		files += figure[0]
		bytes += figure[1]
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if len(own) != 7 || files != expected.Rows || bytes != expected.Bytes {
		t.Errorf("own totals %v add up to %d files, %d bytes; want 7 paths, %d files, %d bytes", own, files, bytes, expected.Rows, expected.Bytes)
	}
	bulkFiles, bulkBytes := expected.PrefixTotals(t, "bulk/")
	if own["bulk/"] != [2]int64{bulkFiles, bulkBytes} || own["missing/"] != [2]int64{} || own["a/b"][0] != 1 {
		t.Errorf("own totals = %v", own)
	}

	profiles := map[string]usage.Profile{}
	rows, err = db.Query("SELECT p.path, f.profile FROM path_profiles AS f JOIN paths AS p USING (path_pk) WHERE f.profile_version = " + fmt.Sprint(usage.ProfileVersion) + " AND f.producer = 'varve'")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var path string
		var stored []byte
		if err := rows.Scan(&path, &stored); err != nil {
			t.Fatal(err)
		}
		text, err := sqlite.DecodeStoredJSON(stored)
		if err != nil {
			t.Fatal(err)
		}
		var profile usage.Profile
		if err := json.Unmarshal(text, &profile); err != nil {
			t.Fatal(err)
		}
		profiles[path] = profile
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"", "a/", "a/c/", "bulk/"} {
		wantFiles, wantBytes := expected.PrefixTotals(t, prefix)
		if total := profiles[prefix].Total; total.Files != wantFiles || total.Bytes != wantBytes {
			t.Errorf("profile of %q holds %d files, %d bytes; want %d, %d", prefix, total.Files, total.Bytes, wantFiles, wantBytes)
		}
	}
	if len(profiles) != 7 {
		t.Errorf("profiles = %d, want 7", len(profiles))
	}

	var stamped string
	var generation int64
	err = db.QueryRow("SELECT lower(hex(h.figures_manifest_sha256)), h.figures_registration_generation - s.registration_generation FROM inventory_selections AS h JOIN storages AS s USING (storage_pk)").Scan(&stamped, &generation)
	if err != nil || "sha256:"+stamped != manifestDigest(t, location) || generation != 0 {
		t.Errorf("stamp = %q, generation off by %d, %v", stamped, generation, err)
	}
}

// A Filesystem has no stored totals, a Bucket with no inventory in use
// has none to count, a storage that is not recorded is not found, and a
// read-only server counts nothing. The refusals of a listing of one
// prefix and of a count that lost a race are checked in order in package
// storage (TestAnalyzeInventoryChecksInOrder) and in the record
// (TestPublishFiguresRefusesAChangedCount).
func TestAnalyzeInventoryRefusals(t *testing.T) {
	record := newWiredRecord(t)
	bucket := record.AddGCSBucket(t, "fixture-gcs")
	status, answer := record.Call(t, http.MethodPost, "/api/v1/storage/"+bucket+"/inventories/analyze", "")
	swathtest.WantError(t, "analyzeInventory with no inventory", status, answer, http.StatusConflict, "INVENTORY_REQUIRED", map[string]any{"storage_id": bucket, "reason": "no_inventory"})

	status, answer = record.Call(t, http.MethodPost, "/api/v1/storage/no-such-storage/inventories/analyze", "")
	swathtest.WantError(t, "analyzeInventory of nothing", status, answer, http.StatusNotFound, "STORAGE_NOT_FOUND", nil)

	opened := openV1Record(t)
	filesystem, _ := opened.InventoryFilesystemID(t)
	serve := wiredServer(t, opened.backend)
	status, answer = serve(http.MethodPost, "/api/v1/storage/"+filesystem.String()+"/inventories/analyze", "")
	swathtest.WantError(t, "analyzeInventory of a Filesystem", status, answer, http.StatusNotImplemented, "NOT_IMPLEMENTED", map[string]any{"storage_id": filesystem.String(), "kind": "filesystem"})

	readOnly, err := OpenReadOnlyServer(t.Context(), record.home, server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })
	status, answer = wiredServer(t, readOnly.backend)(http.MethodPost, "/api/v1/storage/"+bucket+"/inventories/analyze", "")
	swathtest.WantError(t, "analyzeInventory on a read-only server", status, answer, http.StatusForbidden, "READ_ONLY", map[string]any{"reason": "operation"})
}
