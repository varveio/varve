// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"strings"
	"testing"
)

// TestPathWriteTSV checks -o tsv of the commands that write one path: the
// path written as one row, after the header unless --no-header, and
// nothing at all where the answer holds no registration.
func TestPathWriteTSV(t *testing.T) {
	const update = "PATCH " + tsvPathBase + "/path"
	path := answeredPath("answered")
	row := wantedPathRow("answered")
	withoutDescription := strings.Replace(path, `"description":"a\tb\nc"`, `"description":null`, 1)
	withoutAttribute := strings.Replace(path, `,"attributes":{"run":7}`, "", 1)
	rowWithoutDescription := strings.Replace(row, "a\\tb\\nc\t", "\\N\t", 1)
	rowWithoutAttribute := strings.Replace(row, `{"run":7}`, `{}`, 1)

	for _, tc := range []struct {
		name   string
		args   []string
		route  string
		answer standInAnswer
		// stdout is printed with the header, row without it.
		stdout, row string
	}{
		{"register", []string{"register", "archive:requested", "--no-refresh", "--description", "a\tb\nc", "--tag", "team=lab", "--attr-json", "run=7"},
			"POST " + tsvPathBase + "/paths", standInAnswer{http.StatusCreated, `{"registration":` + path + `}`}, tsvPathHeader + row, row},
		{"refresh", []string{"refresh", "archive:requested"}, "POST " + tsvPathBase + "/path/refresh", ok(`{"registration":` + path + `}`), tsvPathHeader + row, row},
		{"edit", []string{"edit", "archive:requested", "--remove-description"}, update, ok(`{"registration":` + withoutDescription + `}`), tsvPathHeader + rowWithoutDescription, rowWithoutDescription},
		{"edit an attribute", []string{"edit", "archive:requested", "--remove-attr", "run"}, update, ok(`{"registration":` + withoutAttribute + `}`), tsvPathHeader + rowWithoutAttribute, rowWithoutAttribute},
		{"tag", []string{"tag", "archive:requested", "team=lab"}, update, ok(`{"registration":` + path + `}`), tsvPathHeader + row, row},
		{"untag", []string{"untag", "archive:requested", "phase"}, update, ok(`{"registration":` + path + `}`), tsvPathHeader + row, row},
		{"edit of a path not registered", []string{"edit", "archive:missing", "--remove-description"}, update, ok(`{"registration":null}`), "", ""},
		{"untag of a path not registered", []string{"untag", "archive:missing", "phase"}, update, ok(`{"registration":null}`), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive": {ok(standInArchive)},
				tc.route:                      {tc.answer},
			})
			args := append(tc.args, "-o", "tsv")
			runAgainst(t, server, args...).check(t, commandRun{stdout: tc.stdout})
			runAgainst(t, server, append(args, "--no-header")...).check(t, commandRun{stdout: tc.row})
		})
	}
}

func TestRefreshInventoryTSV(t *testing.T) {
	const header = "id\tstorage_id\tscope_prefix\tstatus\torigin\tin_use\tresult.file_count\tresult.size_bytes\tfinished_at\tresult.coverage\tcreated_at\tlocation\tresult.unsized_files\tresult.unmeasured_entries\n"
	const inventory = `{"id":"` + standInInventoryID + `","storage_id":"` + tsvPathID +
		`","scope_prefix":null,"status":"pending","origin":"server","files_kept":"in_record","refreshable":false,"in_use":false,"created_at":"` + tsvPathTime + `","location":"listing"}`
	const finished = `{"id":"` + standInInventoryID + `","storage_id":"` + tsvPathID +
		`","scope_prefix":null,"status":"completed","origin":"server","files_kept":"in_record","refreshable":true,"in_use":true,"created_at":"` + tsvPathTime +
		`","finished_at":"` + tsvPathTime + `","location":"listing","result":{"file_count":12,"size_bytes":600,"unsized_files":0,"coverage":"full"}}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                   {ok(standInArchive)},
		"POST " + tsvPathBase + "/path/refresh":         {{http.StatusAccepted, `{"inventory":` + inventory + `}`}},
		"GET /api/v1/inventories/" + standInInventoryID: {ok(finished)},
	})
	prefix := standInInventoryID + "\t" + tsvPathID + "\t\\N\t"
	pending := prefix + "pending\tserver\tfalse\t\\N\t\\N\t\\N\t\\N\t" + tsvPathTime + "\tlisting\t\\N\t\\N\n"
	completed := prefix + "completed\tserver\ttrue\t12\t600\t" + tsvPathTime + "\tfull\t" + tsvPathTime + "\tlisting\t0\t0\n"
	runAgainst(t, server, "refresh", "archive:", "-o", "tsv", "--no-wait").check(t, commandRun{stdout: header + pending})
	runAgainst(t, server, "refresh", "archive:", "-o", "tsv", "--no-header").check(t, commandRun{stdout: completed})
	if got := stand.queries("GET /api/v1/inventories/" + standInInventoryID); len(got) != 1 {
		t.Errorf("getInventory calls = %d, want 1", len(got))
	}
}
