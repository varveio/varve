// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestNoteMeasuredAfter is the note du, ls and find --group-by print
// after a table read from the inventory in use when registered paths in
// scope were measured after it: once, after the table, naming the paths
// the record has newer figures for, with the two steps; and nothing with
// tsv or json.
func TestNoteMeasuredAfter(t *testing.T) {
	const listed = "2026-11-29T09:00:00.000000000Z"
	storage := `{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`
	entries := `{"items": [{"display_name": "run-1", "path": "proj/run-1", "kind": "directory", "subtree": {"file_count": 1, "size_bytes": 1048576}}], "next_cursor": null, "total": 1, "listing": {"source": "inventory", "coverage": "full", "observed_at": "` + listed + `", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}, "warnings": []}`
	usage := `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj", "kind": "directory", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "observed_at": "` + listed + `", "coverage": "full", "subtree": {"file_count": 1, "size_bytes": 1048576}, "children": [], "classes": [], "registered": []}`
	inventory := `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "completed", "result": {"coverage": "full", "file_count": 1, "listing_finished_at": "` + listed + `"}}`
	groups := `{"items": [], "next_cursor": null, "total": 0, "groups": {"owner": {"basis": "partition", "overlaps": false, "total_values": 1, "storages": [{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "basis": "partition", "pricing": null}], "values": [{"value": "dana", "path_count": 1, "file_count": null, "size_bytes": null, "truncated_count": 1, "cost_unknown_count": 1}]}}}`
	// proj/run-0 was refreshed live after the listing too, and its figure
	// was written into the inventory in use, which it names; proj, above
	// it, was summed from that inventory's new version. The inventory has
	// both, and the note counts neither.
	settled := `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj/run-0", "observation": {"kind": "directory", "coverage": "full", "source": "live", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "observed_at": "2026-11-29T10:00:00.000000000Z"}}`
	above := `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj", "observation": {"kind": "directory", "coverage": "full", "source": "inventory", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "observed_at": "2026-11-29T10:00:00.000000000Z"}}`
	newer := `{"items": [` + above + `, ` + settled + `, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj/run-1"}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj/run-2"}], "next_cursor": null, "total": 4}`

	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asPathsQuery(t, r)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/storage/work" || r.URL.Path == "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0":
			_, _ = io.WriteString(w, storage)
		case strings.HasSuffix(r.URL.Path, "/entries"):
			_, _ = io.WriteString(w, entries)
		case strings.HasSuffix(r.URL.Path, "/usage"):
			_, _ = io.WriteString(w, usage)
		case r.URL.Path == "/api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0":
			_, _ = io.WriteString(w, inventory)
		case r.URL.Path == "/api/v1/paths/query":
			var query struct {
				GroupBy []string `json:"group_by"`
				Filter  struct {
					UnderPath  *string  `json:"under_path"`
					StorageIDs []string `json:"storage_ids"`
					Query      string   `json:"query"`
				} `json:"filter"`
			}
			body, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(body, &query); err != nil {
				t.Errorf("query body %s: %v", body, err)
			}
			if len(query.GroupBy) > 0 {
				_, _ = io.WriteString(w, groups)
				return
			}
			asked = append(asked, string(body))
			// The paths measured after the listing: from its end and a
			// nanosecond, in its storage and the scope asked.
			if query.Filter.Query != "refreshed:>=2026-11-29T09:00:00.000000001Z" ||
				len(query.Filter.StorageIDs) != 1 || query.Filter.UnderPath == nil || *query.Filter.UnderPath != "proj" {
				t.Errorf("query for the paths measured after the inventory: %s", body)
			}
			_, _ = io.WriteString(w, newer)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error": {"code": "NOT_FOUND", "message": "no route", "details": {}, "request_id": null}}`)
		}
	}))
	t.Cleanup(server.Close)

	relative := "note: 2 registered paths here were measured after this inventory (run-1, run-2); it does not have their newer figures\n" +
		"  for the newer figure: varve --endpoint " + server.URL + " show work:proj/run-1\n" +
		"  to list work again: varve --endpoint " + server.URL + " inventory create work\n"
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"du", "work:proj"}, relative},
		{[]string{"ls", "work:proj"}, relative},
		{[]string{"find", "work:proj", "--group-by", "owner"}, relative},
	} {
		asked = nil
		stdout, stderr, exit := runCommand(t, append(test.args, "--endpoint", server.URL))
		if exit != exitDone || !strings.HasSuffix(stderr, test.want) || strings.Count(stderr, "measured after") != 1 || len(asked) != 1 {
			t.Errorf("%v: exit %d, %d queries, stdout %q, stderr %q; want the note last:\n%s", test.args, exit, len(asked), stdout, stderr, test.want)
		}

		for _, format := range []string{"tsv", "json"} {
			asked = nil
			_, stderr, exit := runCommand(t, append(test.args, "--endpoint", server.URL, "-o", format))
			if exit != exitDone || strings.Contains(stderr, "measured after") || len(asked) != 0 {
				t.Errorf("%v -o %s: exit %d, %d queries, stderr %q; want no note and no query", test.args, format, exit, len(asked), stderr)
			}
		}
	}
}

// TestShowCostMeasuredAfterUnlisted is show's Cost line for a Bucket
// prefix the inventory in use lists nothing under: not known when the path
// was measured after that inventory and found something, and the
// inventory's real $0 when it was never refreshed or was measured before.
func TestShowCostMeasuredAfterUnlisted(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	const listed = "2026-11-29T09:06:00.000000000Z"
	measured := func(at, kind string) string {
		return `{"path":"proj/run-2/","registered_at":"2026-11-29T09:07:00.000000000Z","observation":{"observed_at":"` + at + `","kind":"` + kind + `","coverage":"full","subtree":{"file_count":1,"size_bytes":3145728}}}`
	}
	usage := `{"observed_at":"` + listed + `","kind":null,"coverage":"full","estimated_storage_cost":{"monthly_usd":"0.000000","billable_bytes":0}}`

	for _, test := range []struct {
		name, path, want string
	}{
		{"measured after", measured("2026-11-29T09:07:00.000000000Z", "prefix"), "Cost:           not known: the inventory as of 2026-11-29 09:06 UTC lists nothing here, and the path was measured after it\n"},
		{"measured absent after", measured("2026-11-29T09:07:00.000000000Z", "absent"), "Cost:           $0 a month, storage only. Inventory as of 2026-11-29 09:06 UTC\n                Deleting these objects may save less.\n"},
		{"measured before", measured("2026-11-29T09:05:00.000000000Z", "prefix"), "Cost:           $0 a month, storage only. Inventory as of 2026-11-29 09:06 UTC\n                Deleting these objects may save less.\n"},
		{"never refreshed", `{"path":"proj/run-2/","registered_at":"2026-11-29T09:07:00.000000000Z"}`, "Cost:           $0 a month, storage only. Inventory as of 2026-11-29 09:06 UTC\n                Deleting these objects may save less.\n"},
	} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":          {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
			"GET /api/v1/storage/" + id + "/path":  {ok(test.path)},
			"GET /api/v1/storage/" + id + "/usage": {ok(usage)},
		})
		got := runAgainst(t, server, "show", "archive:proj/run-2/")
		if got.exit != 0 || !strings.HasSuffix(got.stdout, test.want) {
			t.Errorf("%s: %+v; want the last line %q", test.name, got, test.want)
		}
	}
}

// TestSummaryNoteMeasuredAfter is the note summary prints after its report
// when registered paths under the prefix were measured after the inventory
// it read. The empty report ends with "No files here."
func TestSummaryNoteMeasuredAfter(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	summary := `{"path":"proj/run-2/","observed_at":"2026-11-29T09:06:00.000000000Z","coverage":"full","subtree":{"file_count":0,"size_bytes":0},"direct":{"file_count":0,"size_bytes":0},"covered":{"file_count":0,"size_bytes":0},"outside":{"file_count":0,"size_bytes":0},"descriptors":{"file_count":0,"size_bytes":0},"sampled_file_count":0,"candidate_count":0,"caps":[],"rows":[],"abstained":false}`
	newer := `{"items":[{"storage_id":"` + id + `","path":"proj/run-2/"}],"next_cursor":null,"total":1}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":            {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
		"GET /api/v1/storage/" + id + "/layouts": {ok(summary)},
		"POST /api/v1/paths/query":               {ok(newer)},
	})

	got := runAgainst(t, server, "summary", "archive:proj/run-2/")
	want := "note: 1 registered path here was measured after this inventory (archive:proj/run-2/); it does not have its newer figure\n" +
		"  for the newer figure: varve show archive:proj/run-2/\n" +
		"  to list archive again: varve inventory create archive\n"
	if got.exit != 0 || !strings.HasSuffix(got.stdout, "  No files here.\n") || got.stderr != want {
		t.Fatalf("summary: %+v; want stderr\n%s", got, want)
	}

	var query string
	stand.mu.Lock()
	for _, request := range stand.sent {
		if request.route == "POST /api/v1/paths/query" {
			query = request.body
		}
	}
	stand.mu.Unlock()
	for _, member := range []string{`"under_path":"proj/run-2/"`, `"query":"refreshed:\u003e=2026-11-29T09:06:00.000000001Z"`, `"storage_ids":["` + id + `"]`} {
		if !strings.Contains(query, member) {
			t.Errorf("query %s: want %s", query, member)
		}
	}

	got = runAgainst(t, server, "summary", "archive:proj/run-2/", "-o", "json")
	if got.exit != 0 || got.stderr != "" {
		t.Errorf("summary json: %+v", got)
	}
}

// On a read-only server the note of a path measured after the inventory
// gives no step that writes: not the new inventory, only the read of the
// newer figure.
func TestNoteMeasuredAfterReadOnly(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	summary := `{"path":"proj/run-2/","observed_at":"2026-11-29T09:06:00.000000000Z","coverage":"full","subtree":{"file_count":0,"size_bytes":0},"direct":{"file_count":0,"size_bytes":0},"covered":{"file_count":0,"size_bytes":0},"outside":{"file_count":0,"size_bytes":0},"descriptors":{"file_count":0,"size_bytes":0},"sampled_file_count":0,"candidate_count":0,"caps":[],"rows":[],"abstained":false}`
	newer := `{"items":[{"storage_id":"` + id + `","path":"proj/run-2/"}],"next_cursor":null,"total":1}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":            {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
		"GET /api/v1/storage/" + id + "/layouts": {ok(summary)},
		"POST /api/v1/paths/query":               {ok(newer)},
		"GET /api/v1/record":                     {ok(`{"server": {"read_only": true, "features": []}}`)},
	})

	got := runAgainst(t, server, "summary", "archive:proj/run-2/")
	want := "note: 1 registered path here was measured after this inventory (archive:proj/run-2/); it does not have its newer figure\n" +
		"  for the newer figure: varve show archive:proj/run-2/\n"
	if got.exit != 0 || got.stderr != want {
		t.Fatalf("summary: %+v; want stderr\n%s", got, want)
	}
}

// TestFindGroupsNoteKeepsScope is the note find --group-by prints for an
// unscoped query: its follow-up query keeps the query's scope, naming no
// storage, so Varve's own paths stay left out, and paths of other storages
// it returns are passed over; a storage that no longer has an inventory in
// use does not stop the note of the storages after it.
func TestFindGroupsNoteKeepsScope(t *testing.T) {
	const listed = "2026-11-29T09:00:00.000000000Z"
	bucket := `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket"}`
	storage := `{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`
	inventory := `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "completed", "result": {"coverage": "full", "file_count": 1, "listing_finished_at": "` + listed + `"}}`
	groups := `{"items": [], "next_cursor": null, "total": 0, "groups": {"owner": {"basis": "partition", "overlaps": false, "total_values": 1, "storages": [{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "basis": "partition", "pricing": null}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "basis": "partition", "pricing": null}], "values": [{"value": "dana", "path_count": 2, "file_count": null, "size_bytes": null, "truncated_count": 1, "cost_unknown_count": 1}]}}}`
	newer := `{"items": [{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "other/"}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj/run-1"}], "next_cursor": null, "total": 2}`

	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asPathsQuery(t, r)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg":
			_, _ = io.WriteString(w, bucket)
		case "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0":
			_, _ = io.WriteString(w, storage)
		case "/api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0":
			_, _ = io.WriteString(w, inventory)
		case "/api/v1/paths/query":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"group_by"`) {
				_, _ = io.WriteString(w, groups)
				return
			}
			asked = append(asked, string(body))
			_, _ = io.WriteString(w, newer)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error": {"code": "NOT_FOUND", "message": "no route", "details": {}, "request_id": null}}`)
		}
	}))
	t.Cleanup(server.Close)

	_, stderr, exit := runCommand(t, []string{"find", "--group-by", "owner", "--endpoint", server.URL})
	want := "note: 1 registered path here was measured after this inventory (work:proj/run-1); it does not have its newer figure\n"
	if exit != exitDone || !strings.Contains(stderr, want) || strings.Count(stderr, "measured after") != 1 {
		t.Errorf("exit %d, stderr %q; want the note\n%s", exit, stderr, want)
	}
	if len(asked) != 1 || strings.Contains(asked[0], "storage_ids") || !strings.Contains(asked[0], `"query":"refreshed:\u003e=2026-11-29T09:00:00.000000001Z"`) {
		t.Errorf("queries for the paths measured after the inventory: %q; want one, from the listing's end, naming no storage", asked)
	}
}
