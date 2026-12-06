// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// partialFolder is a record whose Filesystem work holds data/sub, a
// folder that is not registered, with data/sub/locked, which the test
// keeps from being read after the inventory in use listed it in full.
// data, data/sub/open and data/sub/locked/inner are registered.
type partialFolder struct {
	*listerRecord
	inventory string
	locked    string
}

func newPartialFolder(t *testing.T) partialFolder {
	t.Helper()
	return newPartialFolderLocked(t, false)
}

// newPartialFolderLocked is newPartialFolder, with data/sub/locked kept
// from being read before the inventory is listed when lockedFirst, so the
// listing counts it.
func newPartialFolderLocked(t *testing.T, lockedFirst bool) partialFolder {
	t.Helper()
	return newPartialFolderHome(t, lockedFirst, "")
}

// newPartialFolderHome is newPartialFolderLocked with Varve's home at
// home, a folder of the listed tree, so that the listing leaves out its
// own output folder there; "" keeps the home outside the tree.
func newPartialFolderHome(t *testing.T, lockedFirst bool, home string) partialFolder {
	t.Helper()
	work := t.TempDir()
	for name, size := range map[string]int{"data/top.txt": 3, "data/sub/h.txt": 5, "data/sub/open/f.bin": 700, "data/sub/locked/inner/g.bin": 9000} {
		file := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	homeAt := filepath.Join(t.TempDir(), "home")
	if home != "" {
		homeAt = filepath.Join(work, filepath.FromSlash(home))
	}
	record := openListerRecord(t, Home(homeAt), work)
	for _, path := range []string{"data", "data/sub/open", "data/sub/locked/inner"} {
		if status, body := record.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"`+path+`","refresh":false}`); status != http.StatusCreated {
			t.Fatalf("register %s: %d %v", path, status, body)
		}
	}
	locked := filepath.Join(work, "data", "sub", "locked")
	if lockedFirst {
		denyCoverageRead(t, locked)
	}
	listed := listOnce(t, record)
	if lockedFirst {
		assertUnreadCoverage(t, listed["result"].(map[string]any), "truncated", 1)
	} else {
		assertUnreadCoverage(t, listed["result"].(map[string]any), "full", 0)
		denyCoverageRead(t, locked)
	}
	return partialFolder{listerRecord: record, inventory: listed["id"].(string), locked: locked}
}

// refresh refreshes path, answering with the status and the body, raw and
// decoded.
func (folder partialFolder) refresh(t *testing.T, path, request string) (int, string, map[string]any) {
	t.Helper()
	status, body := folder.serve(http.MethodPost, "/api/v1/storage/work/path/refresh?path="+path, request)
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return status, string(raw), body
}

func (folder partialFolder) observation(t *testing.T, path string) map[string]any {
	t.Helper()
	observation, _ := getCoverage(t, folder.listerRecord, "/api/v1/storage/work/path?path="+path)["observation"].(map[string]any)
	return observation
}

func (folder partialFolder) result(t *testing.T) map[string]any {
	t.Helper()
	return folder.listerRecord.inventory(t, folder.inventory)["result"].(map[string]any)
}

// TestUnregisteredFolderPublishesWhatItCouldRead refreshes a folder that is
// not registered and holds a folder that cannot be opened: the read is
// written into the inventory in use with the place it could not read, the
// answer gives the folder's truncated coverage and names no path, a
// registered path inside the locked folder keeps what it had, a sibling
// is full, the registered folder above is truncated, and a refresh of
// each from the inventory says the same. Once the folder can be read, a
// second refresh leaves nothing out anywhere.
func TestUnregisteredFolderPublishesWhatItCouldRead(t *testing.T) {
	folder := newPartialFolder(t)
	inner := folder.observation(t, "data/sub/locked/inner")

	status, raw, answer := folder.refresh(t, "data/sub", `{}`)
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %s", status, raw)
	}
	assertUnreadCoverage(t, answer, "truncated", 1)
	exclusions := answer["exclusions"].(map[string]any)
	if exclusions["permission_denied"] != float64(1) || exclusions["io_error"] != float64(0) || answer["registration"] != nil {
		t.Fatalf("answer = %s, want one entry denied and no registration", raw)
	}
	named := strings.Replace(raw, `"path":"data/sub/locked/inner"`, "", 1)
	if strings.Contains(named, "locked") || strings.Contains(named, "inner") {
		t.Fatalf("answer names a path the read could not read, other than the registered path it kept: %s", raw)
	}
	if answer["updated_count"] != float64(1) || answer["unchanged_count"] != float64(1) {
		t.Fatalf("answer = %s, want the sibling updated and the locked path kept", raw)
	}
	if kept := answer["unchanged"].([]any)[0].(map[string]any); kept["path"] != "data/sub/locked/inner" || kept["reason"] != "not_reached" {
		t.Fatalf("kept = %v, want data/sub/locked/inner not_reached", kept)
	}

	if after := folder.observation(t, "data/sub/locked/inner"); after["observed_at"] != inner["observed_at"] {
		t.Fatalf("path inside the locked folder = %v, want %v kept", after, inner)
	}
	assertUnreadCoverage(t, folder.observation(t, "data/sub/open"), "full", 0)
	assertUnreadCoverage(t, folder.observation(t, "data"), "truncated", 1)
	assertUnreadCoverage(t, folder.result(t), "truncated", 1)

	// A path registered now is first measured from the inventory in use.
	for path, want := range map[string]string{"data/sub/open/f.bin": "full", "data/sub/h.txt": "full", "data/sub/locked": "truncated"} {
		if status, body := folder.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"`+path+`"}`); status != http.StatusCreated {
			t.Fatalf("register %s: %d %v", path, status, body)
		}
		if got := folder.observation(t, path); got["coverage"] != want || got["source"] != "inventory" {
			t.Fatalf("%s read from the inventory = %v, want %s", path, got, want)
		}
	}

	if err := os.Chmod(folder.locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if status, raw, answer := folder.refresh(t, "data/sub", `{}`); status != http.StatusOK || answer["coverage"] != "full" {
		t.Fatalf("second refresh: %d %s, want full", status, raw)
	}
	for _, path := range []string{"data", "data/sub/locked", "data/sub/open", "data/sub/locked/inner"} {
		assertUnreadCoverage(t, folder.observation(t, path), "full", 0)
	}
	assertUnreadCoverage(t, folder.result(t), "full", 0)
}

// TestUnregisteredFolderWithRequireFullWritesNothing refreshes the same
// folder with require_full: it is refused with INCOMPLETE_COVERAGE, and
// neither the inventory, its folder, nor any registered path changes.
func TestUnregisteredFolderWithRequireFullWritesNothing(t *testing.T) {
	folder := newPartialFolder(t)
	digest := folder.result(t)["manifest_digest"]
	above := folder.observation(t, "data")
	files := folderEntries(t, folder.home.InventoriesDirectory())

	status, raw, answer := folder.refresh(t, "data/sub", `{"require_full":true}`)
	if failure, _ := answer["error"].(map[string]any); status != http.StatusUnprocessableEntity || failure["code"] != "INCOMPLETE_COVERAGE" {
		t.Fatalf("refresh: %d %s, want INCOMPLETE_COVERAGE", status, raw)
	}
	if got := folder.result(t)["manifest_digest"]; got != digest {
		t.Fatalf("manifest digest = %v, want %v unchanged", got, digest)
	}
	if got := folder.observation(t, "data"); got["observed_at"] != above["observed_at"] || got["coverage"] != "full" {
		t.Fatalf("data = %v, want %v unchanged", got, above)
	}
	// Swath may leave an empty staging folder behind a refused strict
	// refresh; no file is written and none is removed.
	got := folderEntries(t, folder.home.InventoriesDirectory())
	for entry := range got {
		if !files[entry] && !(strings.HasSuffix(entry, "/") && emptyFolder(t, filepath.Join(folder.home.InventoriesDirectory(), entry))) {
			t.Errorf("inventories folder gained %s", entry)
		}
	}
	for entry := range files {
		if !got[entry] {
			t.Errorf("inventories folder lost %s", entry)
		}
	}
}

// emptyFolder reports whether the folder at location holds nothing.
func emptyFolder(t *testing.T, location string) bool {
	t.Helper()
	entries, err := os.ReadDir(location)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries) == 0
}

// TestRereadFolderUnderAnUnreadOneIsFull refreshes data/sub with
// data/sub/locked unread, then, with locked searchable but still not
// readable, refreshes data/sub/locked/inner, which reads it in full: a
// path registered under inner is full when read from the inventory, while
// locked itself, which no read has read since, stays truncated.
func TestRereadFolderUnderAnUnreadOneIsFull(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS cannot walk through a search-only (0o111) folder, so the refresh honestly leaves data/sub/locked/inner not reached")
	}
	folder := newPartialFolder(t)
	if status, raw, _ := folder.refresh(t, "data/sub", `{}`); status != http.StatusOK {
		t.Fatalf("refresh: %d %s", status, raw)
	}

	if err := os.Chmod(folder.locked, 0o111); err != nil {
		t.Fatal(err)
	}
	if status, raw, answer := folder.refresh(t, "data/sub/locked/inner", `{}`); status != http.StatusOK || answer["registration"].(map[string]any)["observation"].(map[string]any)["coverage"] != "full" {
		t.Fatalf("refresh of inner: %d %s, want full", status, raw)
	}

	for path, want := range map[string]string{"data/sub/locked/inner/g.bin": "full", "data/sub/locked": "truncated"} {
		if status, body := folder.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"`+path+`"}`); status != http.StatusCreated {
			t.Fatalf("register %s: %d %v", path, status, body)
		}
		if got := folder.observation(t, path); got["coverage"] != want || got["source"] != "inventory" {
			t.Fatalf("%s read from the inventory = %v, want %s", path, got, want)
		}
	}
}

// TestFolderUnreadByTheListingAndARefreshIsCountedOnce lists the
// inventory with data/sub/locked unreadable, then refreshes data/sub with
// it still unreadable: the listing records the folder's place, which the
// refresh read again and records itself, so the inventory counts it once,
// exactly.
func TestFolderUnreadByTheListingAndARefreshIsCountedOnce(t *testing.T) {
	folder := newPartialFolderLocked(t, true)
	if status, raw, _ := folder.refresh(t, "data/sub", `{}`); status != http.StatusOK {
		t.Fatalf("refresh: %d %s", status, raw)
	}

	assertUnreadCoverage(t, folder.result(t), "truncated", 1)
	usage := getCoverage(t, folder.listerRecord, "/api/v1/storage/work/usage?path=data")
	if usage["unread_entries"] != float64(1) || usage["unread_entries_only"] != float64(1) {
		t.Fatalf("usage = %v, want one unread entry, exactly", usage)
	}
	entries := getCoverage(t, folder.listerRecord, "/api/v1/storage/work/entries?path=data")
	warnings, _ := json.Marshal(entries["warnings"])
	if !strings.Contains(string(warnings), `{"code":"unread_entries","count":1}`) {
		t.Fatalf("entries warnings = %s, want one unread entry", warnings)
	}
}

// TestUnregisteredFolderWithTooManyUnreadPlacesPublishesTheirCount
// refreshes data/sub with more folders it cannot open than a version
// records one by one: the read publishes, the version records how many,
// and every path read from that range, the inventory too, is truncated
// with no exact count of unread entries, since the version does not say
// where they lie.
func TestUnregisteredFolderWithTooManyUnreadPlacesPublishesTheirCount(t *testing.T) {
	folder := newPartialFolder(t)
	sub := filepath.Dir(folder.locked)
	for index := range 1000 {
		locked := filepath.Join(sub, "many", fmt.Sprintf("d%04d", index))
		if err := os.MkdirAll(locked, 0o755); err != nil {
			t.Fatal(err)
		}
		denyCoverageRead(t, locked)
	}

	status, raw, answer := folder.refresh(t, "data/sub", `{}`)
	if status != http.StatusOK || answer["coverage"] != "truncated" {
		t.Fatalf("refresh: %d %s, want it published truncated", status, raw)
	}
	if denied := answer["exclusions"].(map[string]any)["permission_denied"]; denied != float64(1001) {
		t.Fatalf("permission_denied = %v, want 1001", denied)
	}

	for _, path := range []string{"data/sub/h.txt", "data/sub/open/f.bin"} {
		if status, body := folder.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"`+path+`"}`); status != http.StatusCreated {
			t.Fatalf("register %s: %d %v", path, status, body)
		}
		if got := folder.observation(t, path); got["coverage"] != "truncated" || got["source"] != "inventory" || got["unread_entries_only"] != nil {
			t.Fatalf("%s read from the inventory = %v, want truncated with no exact count", path, got)
		}
	}
	if result := folder.result(t); result["coverage"] != "truncated" || result["unread_entries_only"] != nil {
		t.Fatalf("inventory = %v, want truncated with no exact count", result)
	}
}

// TestUnregisteredFolderKeepsAPathItCouldLookUpButNotList refreshes
// data/sub while data/sub/locked can be searched but not listed: the
// registered folder and file inside it can be looked up by name, but the
// walk cannot reach them. The read publishes as when locked cannot be
// opened at all, and each keeps what it had, not reached.
func TestUnregisteredFolderKeepsAPathItCouldLookUpButNotList(t *testing.T) {
	folder := newPartialFolder(t)
	if err := os.Chmod(folder.locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if status, body := folder.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"data/sub/locked/inner/g.bin"}`); status != http.StatusCreated {
		t.Fatalf("register: %d %v", status, body)
	}
	if err := os.Chmod(folder.locked, 0o111); err != nil {
		t.Fatal(err)
	}
	kept := map[string]any{}
	for _, path := range []string{"data/sub/locked/inner", "data/sub/locked/inner/g.bin"} {
		kept[path] = folder.observation(t, path)["observed_at"]
	}

	status, raw, answer := folder.refresh(t, "data/sub", `{}`)
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %s", status, raw)
	}
	assertUnreadCoverage(t, answer, "truncated", 1)
	unchanged := answer["unchanged"].([]any)
	if answer["unchanged_count"] != float64(2) || len(unchanged) != 2 {
		t.Fatalf("answer = %s, want both paths inside the locked folder kept", raw)
	}
	for _, item := range unchanged {
		item := item.(map[string]any)
		if _, inside := kept[item["path"].(string)]; !inside || item["reason"] != "not_reached" {
			t.Fatalf("kept = %v, want a path inside the locked folder, not reached", item)
		}
	}
	for path, observedAt := range kept {
		if after := folder.observation(t, path); after["observed_at"] != observedAt {
			t.Fatalf("%s = %v, want the observation of %v kept", path, after, observedAt)
		}
	}
}

// TestRequireFullRefusalCountsAPathItCouldLookUpButNotList refreshes
// data/sub with require_full while data/sub/locked can be searched but
// not listed: the refusal counts the registered folder and file inside it,
// which the walk could not reach, as not reached, as a publication would
// keep them.
func TestRequireFullRefusalCountsAPathItCouldLookUpButNotList(t *testing.T) {
	folder := newPartialFolder(t)
	if err := os.Chmod(folder.locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if status, body := folder.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"data/sub/locked/inner/g.bin"}`); status != http.StatusCreated {
		t.Fatalf("register: %d %v", status, body)
	}
	if err := os.Chmod(folder.locked, 0o111); err != nil {
		t.Fatal(err)
	}

	status, raw, answer := folder.refresh(t, "data/sub", `{"require_full":true}`)
	failure, _ := answer["error"].(map[string]any)
	if status != http.StatusUnprocessableEntity || failure["code"] != "INCOMPLETE_COVERAGE" {
		t.Fatalf("refresh: %d %s, want INCOMPLETE_COVERAGE", status, raw)
	}
	if details := failure["details"].(map[string]any); details["not_reached_count"] != float64(2) || details["truncated_count"] != float64(0) {
		t.Fatalf("details = %v, want both paths inside the locked folder not reached", details)
	}
}

// folderEntries are the files and folders under location, by their path
// relative to it, a folder's ending in "/".
func folderEntries(t *testing.T, location string) map[string]bool {
	t.Helper()
	entries := make(map[string]bool)
	err := filepath.WalkDir(location, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == location {
			return err
		}
		relative, err := filepath.Rel(location, path)
		if entry.IsDir() {
			relative += "/"
		}
		entries[relative] = true
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}
