// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// withFolderLimit runs with explore.UsageFolderLimit at limit.
func withFolderLimit(t *testing.T, limit int) {
	t.Helper()
	previous := explore.UsageFolderLimit
	explore.UsageFolderLimit = limit
	t.Cleanup(func() { explore.UsageFolderLimit = previous })
}

// childFolders is a Bucket of one object in each of children folders,
// counted.
func childFolders(t *testing.T, children int) bucketRecord {
	t.Helper()
	store := testobjectstore.New(t, "example-lake")
	store.SetPageSize(1000)
	for child := range children {
		store.Put(fmt.Sprintf("c%04d/x.dat", child), int64(1+child), "STANDARD")
	}
	record := newBucketRecordOn(t, store)
	record.count(t)
	return record
}

// A usage report reads at most UsageFolderLimit folders at once. Of a
// level with more child folders than that, a request for every one is
// answered from the stored totals, the 256 largest and the rest in
// children_left_out, as where the read would take too many rows, and one
// the stored totals do not answer is refused with USAGE_READ_LIMIT,
// reason many_folders, which says that they name the largest alone where
// another order is asked; but for the totals alone, which hold no
// folder. Within the limit, the read lists every one.
func TestUsageHoldsAtMostTheFolderLimit(t *testing.T) {
	record := childFolders(t, 400)
	usageOf := func(query string) (int, map[string]any) {
		t.Helper()
		return record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/usage?path=&"+query, "")
	}

	withFolderLimit(t, 300)
	status, answer := usageOf("depth=1&all_children=true")
	if status != http.StatusOK || len(swathtest.At(answer, "children").([]any)) != 256 || swathtest.At(answer, "children_left_out.folder_count") != float64(144) {
		t.Fatalf("every child of 400 past a limit of 300 = %d %v; want the stored 256 and 144 left out", status, answer["children_left_out"])
	}
	status, answer = usageOf("depth=1&query=ext%3Adat")
	swathtest.WantError(t, "a filtered level of 400 folders past a limit of 300", status, answer, http.StatusUnprocessableEntity, "USAGE_READ_LIMIT",
		map[string]any{"reason": "many_folders", "limit_folders": float64(300), "limit_files": float64(explore.UsageReadLimit), "path": ""})

	status, answer = usageOf("depth=1&sort=name")
	swathtest.WantError(t, "a level of 400 folders by name past a limit of 300", status, answer, http.StatusUnprocessableEntity, "USAGE_READ_LIMIT",
		map[string]any{"reason": "many_folders", "limit_folders": float64(300)})
	if message, _ := swathtest.At(answer, "error.message").(string); !strings.Contains(message, "its stored totals name only its 256 largest, by size") {
		t.Errorf("a level of 400 folders by name past a limit of 300 is refused with %q, which does not say its stored totals name the largest", message)
	}
	status, answer = usageOf("depth=0&query=ext%3Adat")
	if status != http.StatusOK || swathtest.At(answer, "subtree.file_count") != float64(400) || answer["children"] != nil && len(swathtest.At(answer, "children").([]any)) != 0 {
		t.Fatalf("the totals alone of a filtered level of 400 folders past a limit of 300 = %d %v", status, answer)
	}

	withFolderLimit(t, 500)
	status, answer = usageOf("depth=1&all_children=true")
	if status != http.StatusOK || len(swathtest.At(answer, "children").([]any)) != 400 || answer["children_left_out"] != nil {
		t.Fatalf("every child of 400 within a limit of 500 = %d, %d children, %v left out", status, len(swathtest.At(answer, "children").([]any)), answer["children_left_out"])
	}
}

// A read-only server reads fewer rows and holds fewer folders for a usage
// report than a server of one's own machine, and refuses past them what a
// server of one's own machine answers.
func TestAReadOnlyServerReadsLessForAUsageReport(t *testing.T) {
	if readOnlyUsage.Rows >= explore.DefaultUsageReadLimit/10 || readOnlyUsage.Folders >= explore.DefaultUsageFolderLimit/5 {
		t.Fatalf("read-only limits %+v, want well below %d rows and %d folders", readOnlyUsage, explore.DefaultUsageReadLimit, explore.DefaultUsageFolderLimit)
	}
	record := childFolders(t, 40)
	previous := readOnlyUsage
	readOnlyUsage = explore.UsageLimits{Rows: 30, Folders: 20}
	t.Cleanup(func() { readOnlyUsage = previous })
	readOnly, err := OpenReadOnlyServer(t.Context(), Home(record.Lister.Home), server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })
	serve := wiredServer(t, readOnly.backend)

	const filtered = "/api/v1/storage/lake/usage?path=&depth=1&query=ext%3Adat"
	if status, answer := record.Lister.Serve(http.MethodGet, filtered, ""); status != http.StatusOK {
		t.Fatalf("a filtered level of 40 objects on a server of one's own machine = %d %v", status, answer)
	}
	status, answer := serve(http.MethodGet, filtered, "")
	swathtest.WantError(t, "a filtered level of 40 objects past a read-only limit of 30", status, answer, http.StatusUnprocessableEntity, "USAGE_READ_LIMIT",
		map[string]any{"reason": "detail_not_stored", "limit_files": float64(30), "file_count": float64(40)})

	readOnlyUsage = explore.UsageLimits{Rows: 100, Folders: 20}
	readOnly, err = OpenReadOnlyServer(t.Context(), Home(record.Lister.Home), server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })
	status, answer = wiredServer(t, readOnly.backend)(http.MethodGet, filtered, "")
	swathtest.WantError(t, "a filtered level of 40 folders past a read-only limit of 20", status, answer, http.StatusUnprocessableEntity, "USAGE_READ_LIMIT",
		map[string]any{"reason": "many_folders", "limit_folders": float64(20), "limit_files": float64(100)})

	// The totals alone hold no folder.
	status, answer = wiredServer(t, readOnly.backend)(http.MethodGet, "/api/v1/storage/lake/usage?path=&depth=0&query=ext%3Adat", "")
	if status != http.StatusOK || swathtest.At(answer, "subtree.file_count") != float64(40) {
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
	readOnlyUsage = explore.UsageLimits{Rows: 100, Folders: 20}
	t.Cleanup(func() { readOnlyUsage = previous })
	readOnly, err := OpenReadOnlyServer(t.Context(), Home(record.Lister.Home), server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })

	const sorted = "/api/v1/storage/lake/entries?path=&sort=size"
	if status, answer := record.Lister.Serve(http.MethodGet, sorted, ""); status != http.StatusOK {
		t.Fatalf("a level of 40 entries by size on a server of one's own machine = %d %v", status, answer)
	}
	status, answer := wiredServer(t, readOnly.backend)(http.MethodGet, sorted, "")
	swathtest.WantError(t, "a level of 40 entries by size past a read-only limit of 20", status, answer, http.StatusUnprocessableEntity, "SORT_READ_LIMIT",
		map[string]any{"field": "sort", "reason": "entries", "limit_entries": float64(20)})
}

// A sort refused of a key prefix named without its final slash names in
// details.path the key prefix the read answered for.
func TestASortRefusalNamesThePathItAnsweredFor(t *testing.T) {
	store := testobjectstore.New(t, "example-lake")
	for child := range 40 {
		store.Put(fmt.Sprintf("wide/c%04d/x.dat", child), int64(1+child), "STANDARD")
	}
	record := newBucketRecordOn(t, store)
	previous := readOnlyUsage
	readOnlyUsage = explore.UsageLimits{Rows: 100, Folders: 20}
	t.Cleanup(func() { readOnlyUsage = previous })
	readOnly, err := OpenReadOnlyServer(t.Context(), Home(record.Lister.Home), server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })

	status, answer := wiredServer(t, readOnly.backend)(http.MethodGet, "/api/v1/storage/lake/entries?path=wide&sort=size", "")
	swathtest.WantError(t, "a level of 40 entries under wide/ by size past a read-only limit of 20", status, answer, http.StatusUnprocessableEntity, "SORT_READ_LIMIT",
		map[string]any{"field": "sort", "reason": "entries", "limit_entries": float64(20), "path": "wide/"})
}
