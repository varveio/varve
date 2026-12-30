// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestNoteMeasuredAfter is the note du, ls and find --group-by print
// after a table read from the inventory in use when registered paths in
// scope were measured after it: once, after the table, naming the paths
// the record has newer figures for, with the two steps, which keep a typed
// --endpoint; and nothing with
// tsv or json, which ask nothing. The note passes over a path whose
// figure is in that inventory, and Varve's own folders, which carry a
// key of its namespace.
func TestNoteMeasuredAfter(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const listed = "2026-11-29T09:00:00.000000000Z"
	storage := `{"id": "` + id + `", "slug": "work", "kind": "filesystem", "inventory_id": "` + standInInventoryID + `"}`
	entries := `{"items": [{"display_name": "run-1", "path": "proj/run-1", "kind": "directory", "subtree": {"file_count": 1, "size_bytes": 1048576}}], "next_cursor": null, "total": 1, "listing": {"source": "inventory", "coverage": "full", "observed_at": "` + listed + `", "current_through": "` + listed + `", "inventory_id": "` + standInInventoryID + `"}, "warnings": []}`
	usage := func(path string) string {
		return `{"storage_id": "` + id + `", "path": "` + path + `", "kind": "directory", "inventory_id": "` + standInInventoryID + `", "observed_at": "` + listed + `", "current_through": "` + listed + `", "coverage": "full", "subtree": {"file_count": 1, "size_bytes": 1048576}, "children": [], "classes": [], "registered": []}`
	}
	inventory := `{"id": "` + standInInventoryID + `", "status": "completed", "result": {"coverage": "full", "file_count": 1, "listing_finished_at": "` + listed + `", "current_through": "` + listed + `"}}`
	groups := ok(`{"items": [], "next_cursor": null, "total": 0, "groups": {"owner": {"basis": "partition", "overlaps": false, "total_values": 1, "storages": [{"storage_id": "` + id + `", "basis": "partition", "pricing": null}], "values": [{"value": "dana", "path_count": 1, "file_count": null, "size_bytes": null, "truncated_count": 1, "cost_unknown_count": 1}]}}}`)
	// proj/run-0 was refreshed live after the listing too, and its figure
	// was written into the inventory in use, which it names; proj, above
	// it, was summed from that inventory's new version. The inventory has
	// both, and the note counts neither.
	settled := `{"storage_id": "` + id + `", "path": "proj/run-0", "observation": {"kind": "directory", "coverage": "full", "source": "live", "inventory_id": "` + standInInventoryID + `", "observed_at": "2026-11-29T10:00:00.000000000Z", "current_through": "2026-11-29T10:00:00.000000000Z"}}`
	above := `{"storage_id": "` + id + `", "path": "proj", "observation": {"kind": "directory", "coverage": "full", "source": "inventory", "inventory_id": "` + standInInventoryID + `", "observed_at": "2026-11-29T10:00:00.000000000Z", "current_through": "2026-11-29T10:00:00.000000000Z"}}`
	newer := ok(`{"items": [` + above + `, ` + settled + `, {"storage_id": "` + id + `", "path": "proj/run-1", "observation": {"current_through": "2026-11-29T10:00:00.000000000Z"}}, {"storage_id": "` + id + `", "path": "proj/run-2", "observation": {"current_through": "2026-11-29T10:00:00.000000000Z"}}], "next_cursor": null, "total": 4}`)
	// An inventory's own folder, which Varve registered as the inventory
	// ended, and a folder a person registered beside it.
	own := ok(`{"items": [{"storage_id": "` + id + `", "path": ".varveio/inventories/` + id + `/` + standInInventoryID + `", "tags": {"varve.in_use": "true", "varve.inventory_status": "completed"}, "observation": {"current_through": "2026-11-29T10:00:00.000000000Z"}},
		{"storage_id": "` + id + `", "path": ".varveio/inventories/notes", "tags": {}, "observation": {"current_through": "2026-11-29T10:00:00.000000000Z"}}], "next_cursor": null, "total": 2}`)

	relative := "note: 2 registered paths here were measured after this inventory (run-1, run-2); it does not have their newer figures\n" +
		"  for the newer figure: varve show work:proj/run-1\n" +
		"  to list work again: varve inventory create work\n"
	for _, tc := range []struct {
		args    []string
		path    string
		queries []standInAnswer
		want    string
	}{
		{[]string{"du", "work:proj"}, "proj", []standInAnswer{newer}, relative},
		{[]string{"ls", "work:proj"}, "proj", []standInAnswer{newer}, relative},
		{[]string{"find", "work:proj", "--group-by", "owner"}, "proj", []standInAnswer{groups, newer}, relative},
		{[]string{"du", "work:"}, "", []standInAnswer{own}, "note: 1 registered path here was measured after this inventory (.varveio/inventories/notes); it does not have its newer figure\n" +
			"  for the newer figure: varve show work:.varveio/inventories/notes\n" +
			"  to list work again: varve inventory create work\n"},
	} {
		for _, format := range []string{"table", "tsv", "json"} {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work":                      {ok(storage)},
				"GET /api/v1/storage/" + id:                     {ok(storage)},
				"GET /api/v1/storage/" + id + "/entries":        {ok(entries)},
				"GET /api/v1/storage/" + id + "/usage":          {ok(usage(tc.path))},
				"GET /api/v1/inventories/" + standInInventoryID: {ok(inventory)},
				"POST /api/v1/paths/query":                      tc.queries,
			})
			// A typed --endpoint is in the steps, as in every step.
			stdout, stderr, exit := runCommand(t, append(tc.args, "-o", format, "--endpoint", server.URL))
			got := commandRun{stdout, stderr, exit}
			want := strings.ReplaceAll(tc.want, "varve ", "varve --endpoint "+server.URL+" ")

			var asked []string
			for _, sent := range stand.sent {
				if sent.route == "POST /api/v1/paths/query" && !strings.Contains(sent.body, `"group_by"`) {
					asked = append(asked, sent.body)
				}
			}
			if format != "table" {
				if got.exit != exitDone || strings.Contains(got.stderr, "measured after") || len(asked) != 0 {
					t.Errorf("%v -o %s: %+v, %d queries; want no note and no query", tc.args, format, got, len(asked))
				}
				continue
			}
			if got.exit != exitDone || !strings.HasSuffix(got.stderr, want) || strings.Count(got.stderr, "measured after") != 1 || len(asked) != 1 {
				t.Fatalf("%v: %+v, %d queries; want the note last:\n%s", tc.args, got, len(asked), want)
			}
			// The paths measured after the listing: from its end and a
			// microsecond, in its storage and the scope asked.
			var query struct {
				Filter struct {
					UnderPath  *string  `json:"under_path"`
					StorageIDs []string `json:"storage_ids"`
					Query      string   `json:"query"`
				} `json:"filter"`
			}
			if err := json.Unmarshal([]byte(asked[0]), &query); err != nil || query.Filter.Query != "refreshed:>=2026-11-29T09:00:00.000001Z" ||
				len(query.Filter.StorageIDs) != 1 || query.Filter.UnderPath == nil || *query.Filter.UnderPath != tc.path {
				t.Errorf("%v: query for the paths measured after the inventory: %s", tc.args, asked[0])
			}
		}
	}
}

// TestSummaryNoteOutdatedAlgorithm is the note under stored patterns that
// another release found: with the analysis that finds them again, but on a
// read-only server, and in the table alone.
func TestSummaryNoteOutdatedAlgorithm(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	summary := `{"path":"proj/run-2/","observed_at":"2026-11-29T09:06:00.000000000Z","current_through":"2026-11-29T09:06:00.000000000Z","coverage":"full","subtree":{"file_count":0,"size_bytes":0},"direct":{"file_count":0,"size_bytes":0},"covered":{"file_count":0,"size_bytes":0},"outside":{"file_count":0,"size_bytes":0},"descriptors":{"file_count":0,"size_bytes":0},"sampled_file_count":0,"candidate_count":0,"caps":[],"rows":[],"abstained":true,"algorithm_version":"sample-frozen-17","outdated_algorithm":true}`
	const note = "note: another release of Varve found these patterns; this one may find others\n"
	for _, tc := range []struct {
		readOnly bool
		format   string
		want     string
	}{
		{false, "table", note + "  to find them again: varve inventory analyze archive --pattern-counts fresh\n"},
		{true, "table", note},
		{false, "tsv", ""},
		{false, "json", ""},
	} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":                  {ok(standInInventoried)},
			"GET /api/v1/storage/" + id + "/path-patterns": {ok(summary)},
			"POST /api/v1/paths/query":                     {ok(`{"items":[],"next_cursor":null,"total":0}`)},
			"GET /api/v1/record":                           {fixtureAnswer(t, 200, map[string]any{"server": map[string]any{"read_only": tc.readOnly, "features": []string{}}})},
		})
		if got := runAgainst(t, server, "patterns", "archive:proj/run-2/", "-o", tc.format); got.exit != 0 || got.stderr != tc.want {
			t.Errorf("read-only %t, %s: %+v; want stderr\n%s", tc.readOnly, tc.format, got, tc.want)
		}
	}
}

// TestSummaryNoteMeasuredAfter is the note summary prints after its report
// when registered paths under the prefix were measured after the inventory
// it read, from the listing's end, in its storage, under the prefix; on a
// read-only server it gives no step that writes, not the new inventory,
// only the read of the newer figure. The empty report ends with "No files
// here."; -o json prints no note.
func TestSummaryNoteMeasuredAfter(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	summary := `{"path":"proj/run-2/","observed_at":"2026-11-29T09:06:00.000000000Z","current_through":"2026-11-29T09:06:00.000000000Z","coverage":"full","subtree":{"file_count":0,"size_bytes":0},"direct":{"file_count":0,"size_bytes":0},"covered":{"file_count":0,"size_bytes":0},"outside":{"file_count":0,"size_bytes":0},"descriptors":{"file_count":0,"size_bytes":0},"sampled_file_count":0,"candidate_count":0,"caps":[],"rows":[],"algorithm_version":"sample-frozen-22","abstained":false}`
	newer := `{"items":[{"storage_id":"` + id + `","path":"proj/run-2/","observation":{"current_through":"2026-11-29T10:00:00.000000000Z"}}],"next_cursor":null,"total":1}`
	note := "note: 1 registered path here was measured after this inventory (archive:proj/run-2/); it does not have its newer figure\n" +
		"  for the newer figure: varve show archive:proj/run-2/\n"
	for _, tc := range []struct {
		readOnly bool
		want     string
	}{
		{false, note + "  to list archive again: varve inventory create archive\n"},
		{true, note},
	} {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":                  {ok(standInInventoried)},
			"GET /api/v1/storage/" + id + "/path-patterns": {ok(summary)},
			"POST /api/v1/paths/query":                     {ok(newer)},
			"GET /api/v1/record":                           {fixtureAnswer(t, 200, map[string]any{"server": map[string]any{"read_only": tc.readOnly, "features": []string{}}})},
		})

		got := runAgainst(t, server, "patterns", "archive:proj/run-2/")
		if got.exit != 0 || !strings.HasSuffix(got.stdout, "  No files here.\n") || got.stderr != tc.want {
			t.Fatalf("read-only %t: %+v; want stderr\n%s", tc.readOnly, got, tc.want)
		}
		var query sentRequest
		for _, sent := range stand.sent {
			if sent.route == "POST /api/v1/paths/query" {
				query = sent
			}
		}
		for _, member := range []string{`"under_path":"proj/run-2/"`, `"query":"refreshed:\u003e=2026-11-29T09:06:00.000001Z"`, `"storage_ids":["` + id + `"]`} {
			if !strings.Contains(query.body, member) {
				t.Errorf("read-only %t: query %s: want %s", tc.readOnly, query.body, member)
			}
		}

		got = runAgainst(t, server, "patterns", "archive:proj/run-2/", "-o", "json")
		if got.exit != 0 || got.stderr != "" {
			t.Errorf("summary json: %+v", got)
		}
	}
}

// TestFindGroupsNoteKeepsScope is the note find --group-by prints for an
// unscoped query: its follow-up query keeps the query's scope, naming no
// storage, so Varve's own paths stay left out, and paths of other storages
// it returns are passed over; a storage that no longer has an inventory in
// use does not stop the note of the storages after it.
func TestFindGroupsNoteKeepsScope(t *testing.T) {
	const listed = "2026-11-29T09:00:00.000000000Z"
	bucket := `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket", "reader": "server"}`
	storage := `{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem", "inventory_id": "` + standInInventoryID + `"}`
	inventory := `{"id": "` + standInInventoryID + `", "status": "completed", "result": {"coverage": "full", "file_count": 1, "listing_finished_at": "` + listed + `", "current_through": "` + listed + `"}}`
	groups := `{"items": [], "next_cursor": null, "total": 0, "groups": {"owner": {"basis": "partition", "overlaps": false, "total_values": 1, "storages": [{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "basis": "partition", "pricing": null}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "basis": "partition", "pricing": null}], "values": [{"value": "dana", "path_count": 2, "file_count": null, "size_bytes": null, "truncated_count": 1, "cost_unknown_count": 1}]}}}`
	newer := `{"items": [{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "other/", "observation": {"current_through": "2026-11-29T10:00:00.000000000Z"}}, {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "proj/run-1", "observation": {"current_through": "2026-11-29T10:00:00.000000000Z"}}], "next_cursor": null, "total": 2}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg":   {ok(bucket)},
		"GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0":   {ok(storage)},
		"GET /api/v1/inventories/" + standInInventoryID: {ok(inventory)},
		"POST /api/v1/paths/query":                      {ok(groups), ok(newer)},
	})

	got := runAgainst(t, server, "find", "--group-by", "owner")
	want := "note: 1 registered path here was measured after this inventory (work:proj/run-1); it does not have its newer figure\n"
	if got.exit != exitDone || !strings.Contains(got.stderr, want) || strings.Count(got.stderr, "measured after") != 1 {
		t.Errorf("%+v; want the note\n%s", got, want)
	}
	var asked []string
	for _, sent := range stand.sent {
		if sent.route == "POST /api/v1/paths/query" && !strings.Contains(sent.body, `"group_by"`) {
			asked = append(asked, sent.body)
		}
	}
	if len(asked) != 1 || strings.Contains(asked[0], "storage_ids") || !strings.Contains(asked[0], `"query":"refreshed:\u003e=2026-11-29T09:00:00.000001Z"`) {
		t.Errorf("queries for the paths measured after the inventory: %q; want one, from the listing's end, naming no storage", asked)
	}
}

// TestFindGroupNotesGiveNoStep is the notes of the paths of a group that
// add no figure of their own: those never refreshed, said as registered
// after the inventory in use, which lists nothing there, where every
// storage of the group is a Bucket on the partition rule, and as never
// refreshed for a Filesystem, which has no inventory analysis; those with
// no figures yet; and those whose files the path above them adds. None
// gives a step, and find asks nothing more to write them.
func TestFindGroupNotesGiveNoStep(t *testing.T) {
	const bucket = "bk_d6jc2u0fctc5g3p2m7hg"
	const filesystem = "fs_d6jc2s8fctc5g3p2m7g0"
	archive := ok(`{"id": "` + bucket + `", "slug": "archive", "kind": "bucket", "reader": "server", "live_listing": true, "inventory_id": "` + standInInventoryID + `"}`)
	work := ok(`{"id": "` + filesystem + `", "slug": "work", "kind": "filesystem", "inventory_id": null}`)
	for _, test := range []struct {
		name, storage, basis, counts, want string
	}{
		{"never refreshed", bucket, "subtree", `"unobserved_count": 2, "without_stored_totals_count": 0, "totals_in_ancestor_count": 0`,
			"note: owner: 2 paths were never refreshed and are not in FILES or SIZE\n"},
		{"registered after the inventory", bucket, "partition", `"unobserved_count": 1, "without_stored_totals_count": 0, "totals_in_ancestor_count": 0`,
			"note: owner: 1 path was registered after the inventory in use, which lists nothing there, and is not in FILES or SIZE\n"},
		{"no figures", bucket, "partition", `"unobserved_count": 0, "without_stored_totals_count": 2, "totals_in_ancestor_count": 1`,
			"note: owner: 2 paths have no stored totals yet and are not in FILES or SIZE; an inventory analysis stores them (varve inventory analyze --help)\n" +
				"note: owner: 1 path has no stored totals of its own yet; its files are in FILES and SIZE under the registered path above it; an inventory analysis stores them (varve inventory analyze --help)\n"},
		{"never refreshed in a Filesystem", filesystem, "partition", `"unobserved_count": 1`,
			"note: owner: 1 path was never refreshed and is not in FILES or SIZE\n"},
	} {
		groups := `{"items": [], "next_cursor": null, "total": 0, "groups": {"owner": {"basis": "` + test.basis + `", "overlaps": false, "total_values": 1, "storages": [{"storage_id": "` + test.storage + `", "basis": "` + test.basis + `", "pricing": null}], "values": [{"value": "nina", "path_count": 3, "file_count": null, "size_bytes": null, ` + test.counts + `, "cost_unknown_count": 3}]}}}`
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/paths/query":                      {ok(groups)},
			"GET /api/v1/storage/" + bucket:                 {archive},
			"GET /api/v1/storage/" + filesystem:             {work},
			"GET /api/v1/inventories/" + standInInventoryID: {ok(`{"id": "` + standInInventoryID + `", "origin": "server", "files_kept": "in_record", "refreshable": false, "status": "running", "result": null}`)},
		})
		got := runAgainst(t, server, "find", "--group-by", "owner")
		if got.exit != exitDone || !strings.HasSuffix(got.stderr, test.want) || strings.Contains(got.stderr, "  to ") {
			t.Errorf("%s: %+v; want the notes\n%s", test.name, got, test.want)
		}
		for _, sent := range stand.sent {
			if sent.route == "POST /api/v1/paths/query" && !strings.Contains(sent.body, `"group_by"`) || sent.route == "GET /api/v1/record" {
				t.Errorf("%s: asks %s %s", test.name, sent.route, sent.body)
			}
		}
	}
}
