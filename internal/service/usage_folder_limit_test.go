// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

// withFolderLimit runs with storage.UsageFolderLimit at limit.
func withFolderLimit(t *testing.T, limit int) {
	t.Helper()
	previous := storage.UsageFolderLimit
	storage.UsageFolderLimit = limit
	t.Cleanup(func() { storage.UsageFolderLimit = previous })
}

// childFolders is a Bucket of one object in each of children folders.
func childFolders(t *testing.T, children int) bucketRecord {
	t.Helper()
	store := newObjectStore(t, "example-lake")
	store.pageSize = 1000
	for child := range children {
		store.put(fmt.Sprintf("c%04d/x.dat", child), int64(1+child), "STANDARD")
	}
	return newBucketRecordOn(t, store)
}

// A usage report reads at most UsageFolderLimit folders at once. Of a
// level with more child folders than that, a read of them is refused with
// USAGE_FILE_LIMIT, reason many_folders, in any order and with a filter;
// but for the totals alone, which hold no folder. Within the limit, the
// read lists every one.
func TestUsageHoldsAtMostTheFolderLimit(t *testing.T) {
	record := childFolders(t, 400)
	usageOf := func(query string) (int, map[string]any) {
		t.Helper()
		return record.lister.serve(http.MethodGet, "/api/v1/storage/lake/usage?path=&"+query, "")
	}

	withFolderLimit(t, 300)
	status, answer := usageOf("depth=1")
	wantError(t, "a level of 400 folders past a limit of 300", status, answer, http.StatusUnprocessableEntity, "USAGE_FILE_LIMIT",
		map[string]any{"reason": "many_folders", "limit_folders": float64(300), "path": ""})
	status, answer = usageOf("depth=1&query=ext%3Adat")
	wantError(t, "a filtered level of 400 folders past a limit of 300", status, answer, http.StatusUnprocessableEntity, "USAGE_FILE_LIMIT",
		map[string]any{"reason": "many_folders", "limit_folders": float64(300), "path": ""})
	status, answer = usageOf("depth=1&sort=name")
	wantError(t, "a level of 400 folders by name past a limit of 300", status, answer, http.StatusUnprocessableEntity, "USAGE_FILE_LIMIT",
		map[string]any{"reason": "many_folders", "limit_folders": float64(300)})
	status, answer = usageOf("depth=0&query=ext%3Adat")
	if status != http.StatusOK || at(answer, "subtree.file_count") != float64(400) || answer["children"] != nil && len(at(answer, "children").([]any)) != 0 {
		t.Fatalf("the totals alone of a filtered level of 400 folders past a limit of 300 = %d %v", status, answer)
	}

	withFolderLimit(t, 500)
	status, answer = usageOf("depth=1")
	if status != http.StatusOK || len(at(answer, "children").([]any)) != 400 {
		t.Fatalf("every child of 400 within a limit of 500 = %d %v", status, answer)
	}
}

// A read-only server holds fewer folders for a usage report than a server
// of one's own machine, and refuses past them what a server of one's own
// machine answers.
func TestAReadOnlyServerReadsLessForAUsageReport(t *testing.T) {
	if readOnlyUsage.Rows >= storage.DefaultUsageReadLimit/10 || readOnlyUsage.Folders >= storage.DefaultUsageFolderLimit/5 {
		t.Fatalf("read-only limits %+v, want well below %d rows and %d folders", readOnlyUsage, storage.DefaultUsageReadLimit, storage.DefaultUsageFolderLimit)
	}
	record := childFolders(t, 40)
	previous := readOnlyUsage
	readOnlyUsage = storage.UsageLimits{Rows: 100, Folders: 20}
	t.Cleanup(func() { readOnlyUsage = previous })
	readOnly, err := OpenReadOnlyServer(t.Context(), record.lister.home, server.BuildStamp{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })

	const filtered = "/api/v1/storage/lake/usage?path=&depth=1&query=ext%3Adat"
	if status, answer := record.lister.serve(http.MethodGet, filtered, ""); status != http.StatusOK {
		t.Fatalf("a filtered level of 40 objects on a server of one's own machine = %d %v", status, answer)
	}
	status, answer := wiredServer(t, readOnly.backend)(http.MethodGet, filtered, "")
	wantError(t, "a filtered level of 40 folders past a read-only limit of 20", status, answer, http.StatusUnprocessableEntity, "USAGE_FILE_LIMIT",
		map[string]any{"reason": "many_folders", "limit_folders": float64(20)})

	// The totals alone hold no folder.
	status, answer = wiredServer(t, readOnly.backend)(http.MethodGet, "/api/v1/storage/lake/usage?path=&depth=0&query=ext%3Adat", "")
	if status != http.StatusOK || at(answer, "subtree.file_count") != float64(40) {
		t.Fatalf("the totals alone of a filtered level of 40 folders past a read-only limit of 20 = %d %v", status, answer)
	}
}

// A read-only server orders a level by anything but name only where it
// has at most as many entries as a usage report holds folders: each
// entry is held and sized as a folder of the report is. A server of
// one's own machine orders it.
func TestAReadOnlyServerSortsAtMostTheFolderLimit(t *testing.T) {
	record := childFolders(t, 40)
	previous := readOnlyUsage
	readOnlyUsage = storage.UsageLimits{Rows: 100, Folders: 20}
	t.Cleanup(func() { readOnlyUsage = previous })
	readOnly, err := OpenReadOnlyServer(t.Context(), record.lister.home, server.BuildStamp{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })

	const sorted = "/api/v1/storage/lake/entries?path=&sort=size"
	if status, answer := record.lister.serve(http.MethodGet, sorted, ""); status != http.StatusOK {
		t.Fatalf("a level of 40 entries by size on a server of one's own machine = %d %v", status, answer)
	}
	status, answer := wiredServer(t, readOnly.backend)(http.MethodGet, sorted, "")
	wantError(t, "a level of 40 entries by size past a read-only limit of 20", status, answer, http.StatusUnprocessableEntity, "SORT_ROW_LIMIT",
		map[string]any{"field": "sort", "reason": "entries", "limit_rows": float64(20)})
}

// A sort refused of a key prefix named without its final slash names in
// details.path the key prefix the read answered for.
func TestASortRefusalNamesThePathItAnsweredFor(t *testing.T) {
	store := newObjectStore(t, "example-lake")
	for child := range 40 {
		store.put(fmt.Sprintf("wide/c%04d/x.dat", child), int64(1+child), "STANDARD")
	}
	record := newBucketRecordOn(t, store)
	previous := readOnlyUsage
	readOnlyUsage = storage.UsageLimits{Rows: 100, Folders: 20}
	t.Cleanup(func() { readOnlyUsage = previous })
	readOnly, err := OpenReadOnlyServer(t.Context(), record.lister.home, server.BuildStamp{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })

	status, answer := wiredServer(t, readOnly.backend)(http.MethodGet, "/api/v1/storage/lake/entries?path=wide&sort=size", "")
	wantError(t, "a level of 40 entries under wide/ by size past a read-only limit of 20", status, answer, http.StatusUnprocessableEntity, "SORT_ROW_LIMIT",
		map[string]any{"field": "sort", "reason": "entries", "limit_rows": float64(20), "path": "wide/"})
}
