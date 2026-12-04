// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	swath "github.com/varveio/swath/command"
)

func TestUnreadEntriesOnlySurvivesReopen(t *testing.T) {
	work := t.TempDir()
	home := Home(filepath.Join(t.TempDir(), "home"))
	data := filepath.Join(work, "data")
	locked := filepath.Join(data, "locked")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "locked/hidden"} {
		if err := os.WriteFile(filepath.Join(data, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	denyCoverageRead(t, locked)

	record := openListerRecord(t, home, work)
	if status, body := record.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"data","refresh":false}`); status != http.StatusCreated {
		t.Fatalf("register: %d %v", status, body)
	}
	refreshCoverage(t, record, `{"source":"live"}`)
	assertUnreadCoverage(t, observedCoverage(t, record), "truncated", 1)

	ended := listOnce(t, record)
	id := ended["id"].(string)
	if ended["in_use"] != true {
		t.Fatalf("settled listing is not in use: %v", ended)
	}
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}
	record = openListerRecord(t, home, work)

	assertUnreadCoverage(t, record.inventory(t, id)["result"].(map[string]any), "truncated", 1)
	assertUnreadCoverage(t, getCoverage(t, record, "/api/v1/storage/work/usage?path=data"), "truncated", 1)
	machine := getCoverage(t, record, "/api/v1/machines/-/usage?path="+url.QueryEscape(data))
	assertUnreadCoverage(t, machine, "truncated", 1)

	pageRoute := "/api/v1/storage/work/entries?source=inventory&path=data&limit=1"
	page := getCoverage(t, record, pageRoute)
	assertInventoryPageUnreadCoverage(t, page)
	cursor, ok := page["next_cursor"].(string)
	if !ok || cursor == "" {
		t.Fatalf("first page has no continuation: %v", page)
	}
	next := getCoverage(t, record, pageRoute+"&cursor="+url.QueryEscape(cursor))
	assertInventoryPageUnreadCoverage(t, next)

	refreshCoverage(t, record, `{"source":"inventory"}`)
	assertUnreadCoverage(t, observedCoverage(t, record), "truncated", 1)
}

func TestUnreadEntriesOnlyOmittedAfterBudgetStop(t *testing.T) {
	work := t.TempDir()
	data := filepath.Join(work, "data")
	locked := filepath.Join(data, "locked")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	// Make one branch exceed the budget. The walk is concurrent, so the
	// denied directory may or may not have been reported when it stops.
	deep := filepath.Join(data, "deep")
	for range 40 {
		deep = filepath.Join(deep, "more")
		if err := os.MkdirAll(deep, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	denyCoverageRead(t, locked)
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), work)
	if status, body := record.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"data","refresh":false}`); status != http.StatusCreated {
		t.Fatalf("register: %d %v", status, body)
	}
	refreshCoverage(t, record, `{"source":"live","max_entry_count":32}`)
	observation := observedCoverage(t, record)
	exclusions := observation["exclusions"].(map[string]any)
	if exclusions["over_budget"] == float64(0) {
		t.Fatalf("the walk must hit its entry budget: %v", exclusions)
	}
	assertUnreadCoverage(t, observation, "truncated", 0)
}

func TestUnreadEntriesOnlyAbsentForFilteredAndNamesListings(t *testing.T) {
	work := t.TempDir()
	for _, name := range []string{"visible", "hidden"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), work)

	for _, test := range []struct {
		name     string
		flags    []string
		coverage string
	}{
		{"filtered", []string{"--exclude", "hidden"}, "truncated"},
		{"names", []string{"--metadata", "names"}, "full"},
	} {
		t.Run(test.name, func(t *testing.T) {
			location := filepath.Join(t.TempDir(), "listing")
			args := append([]string{"list", work, "-o", location}, test.flags...)
			if code := swath.Main(t.Context(), "test", args, io.Discard, os.Stderr); code != 0 {
				t.Fatalf("list = %d", code)
			}
			body := fmt.Sprintf(`{"location":%q,"use":false}`, location)
			status, imported := record.serve(http.MethodPost, "/api/v1/storage/work/inventories/import", body)
			if status != http.StatusCreated {
				t.Fatalf("import: %d %v", status, imported)
			}
			inventory := imported["inventory"].(map[string]any)
			shown := record.inventory(t, inventory["id"].(string))
			assertUnreadCoverage(t, shown["result"].(map[string]any), test.coverage, 0)
		})
	}
}

func assertInventoryPageUnreadCoverage(t *testing.T, page map[string]any) {
	t.Helper()
	assertUnreadCoverage(t, page["listing"].(map[string]any), "truncated", 1)
	warnings := page["warnings"].([]any)
	if len(warnings) != 1 {
		t.Fatalf("page warnings = %v, want one unread_entries warning", warnings)
	}
	warning := warnings[0].(map[string]any)
	if warning["code"] != "unread_entries" || warning["count"] != float64(1) {
		t.Fatalf("page warning = %v, want unread_entries counted once", warning)
	}
}

func denyCoverageRead(t *testing.T, path string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 does not deny root")
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o700); err != nil {
			t.Error(err)
		}
	})
}

func refreshCoverage(t *testing.T, record *listerRecord, request string) {
	t.Helper()
	if status, body := record.serve(http.MethodPost, "/api/v1/storage/work/path/refresh?path=data", request); status != http.StatusOK {
		t.Fatalf("refresh: %d %v", status, body)
	}
}

func observedCoverage(t *testing.T, record *listerRecord) map[string]any {
	t.Helper()
	return getCoverage(t, record, "/api/v1/storage/work/path?path=data")["observation"].(map[string]any)
}

func getCoverage(t *testing.T, record *listerRecord, route string) map[string]any {
	t.Helper()
	status, body := record.serve(http.MethodGet, route, "")
	if status != http.StatusOK {
		t.Fatalf("%s: %d %v", route, status, body)
	}
	return body
}

func assertUnreadCoverage(t *testing.T, body map[string]any, coverage string, unread int64) {
	t.Helper()
	value, present := body["unread_entries_only"]
	if body["coverage"] != coverage || present != (unread > 0) || present && value != float64(unread) {
		t.Fatalf("coverage = %v, unread_entries_only = %v (present %t), want %s with %d (zero means absent)", body["coverage"], value, present, coverage, unread)
	}
}
