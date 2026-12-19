// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

const (
	tsvPathID     = "bk_d6jc2u0fctc5g3p2m7hg"
	tsvPathBase   = "/api/v1/storage/" + tsvPathID
	tsvPathTime   = "2026-11-24T03:10:00.000000000Z"
	tsvPathHeader = "storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tattributes\tunsized_files\tunmeasured_entries\n"
)

func answeredPath(path string) string {
	return `{"storage_id":"` + tsvPathID + `","path":"` + path +
		`","registered_at":"` + tsvPathTime + `","description":"a\tb\nc","tags":{"team":"lab"},"attributes":{"run":7}}`
}

func wantedPathRow(path string) string {
	return tsvPathID + "\t" + path + strings.Repeat("\t\\N", 7) + "\t" +
		tsvPathTime + "\t{\"team\":\"lab\"}\ta\\tb\\nc\t{\"run\":7}\t\\N\t\\N\n"
}

func TestRegisterTSVExactRowsAndNoHeader(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":    {ok(standInArchive)},
		"POST " + tsvPathBase + "/paths": {{http.StatusCreated, `{"registration":` + answeredPath("answered") + `}`}},
	})
	args := []string{"register", "archive:requested", "--no-refresh", "--description", "a\tb\nc", "--tag", "team=lab", "--attr-json", "run=7", "-o", "tsv"}
	row := wantedPathRow("answered")
	runAgainst(t, server, args...).check(t, commandRun{stdout: tsvPathHeader + row})
	runAgainst(t, server, append(args, "--no-header")...).check(t, commandRun{stdout: row})
}

func TestAttributeReadTSV(t *testing.T) {
	path := answeredPath("answered")
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":   {ok(standInArchive)},
		"GET " + tsvPathBase + "/path":  {ok(path)},
		"GET " + tsvPathBase + "/paths": {ok(`{"items":[` + path + `],"next_cursor":null,"total":1}`)},
	})
	row := wantedPathRow("answered")
	for _, args := range [][]string{
		{"show", "archive:requested", "-o", "tsv"},
		{"paths", "archive:", "--nearest", "-o", "tsv"},
	} {
		runAgainst(t, server, args...).check(t, commandRun{stdout: tsvPathHeader + row})
		runAgainst(t, server, append(args, "--no-header")...).check(t, commandRun{stdout: row})
	}
}

func TestPathMutationTSV(t *testing.T) {
	path := answeredPath("answered")
	withoutAttribute := strings.Replace(path, `,"attributes":{"run":7}`, "", 1)
	for _, tc := range []struct {
		name  string
		args  []string
		route string
		body  string
	}{
		{"refresh", nil, "POST " + tsvPathBase + "/path/refresh", `{"registration":` + path + `}`},
		{"edit", []string{"--remove-description"}, "PATCH " + tsvPathBase + "/path", `{"registration":` + strings.Replace(path, `"description":"a\tb\nc"`, `"description":null`, 1) + `}`},
		{"edit-attribute", []string{"--remove-attr", "run"}, "PATCH " + tsvPathBase + "/path", `{"registration":` + withoutAttribute + `}`},
		{"tag", []string{"team=lab"}, "PATCH " + tsvPathBase + "/path", `{"registration":` + path + `}`},
		{"untag", []string{"phase"}, "PATCH " + tsvPathBase + "/path", `{"registration":` + path + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive": {ok(standInArchive)},
				tc.route:                      {ok(tc.body)},
			})
			command := strings.SplitN(tc.name, "-", 2)[0]
			args := append([]string{command, "archive:requested", "-o", "tsv"}, tc.args...)
			row := wantedPathRow("answered")
			if tc.name == "edit" {
				row = strings.Replace(row, "a\\tb\\nc\t", "\\N\t", 1)
			}
			if tc.name == "edit-attribute" {
				row = strings.Replace(row, `{"run":7}`, `{}`, 1)
			}
			runAgainst(t, server, args...).check(t, commandRun{stdout: tsvPathHeader + row})
			runAgainst(t, server, append(args, "--no-header")...).check(t, commandRun{stdout: row})
		})
	}
}

func TestEmptyPathRegistrationTSV(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":    {ok(standInArchive)},
		"PATCH " + tsvPathBase + "/path": {ok(`{"registration":null}`)},
	})
	for _, args := range [][]string{
		{"edit", "archive:missing", "--remove-description", "-o", "tsv"},
		{"untag", "archive:missing", "phase", "-o", "tsv"},
	} {
		runAgainst(t, server, args...).check(t, commandRun{})
		runAgainst(t, server, append(args, "--no-header")...).check(t, commandRun{})
	}
}

func TestRegisterBatchTSV(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(standInArchive)},
		"POST " + tsvPathBase + "/paths/batch": {ok(`{"items":[` +
			`{"status":"created","result":{"registration":` + answeredPath("second") + `}},` +
			`{"status":"invalid","result":null},` +
			`{"status":"created","result":{"registration":` + answeredPath("first") + `}}]}`)},
	})
	const input = `{"items":[{"path":"first"},{"path":"missing"},{"path":"second"}]}`
	args := []string{"register", "archive:", "-f", "-", "-o", "tsv"}
	rows := wantedPathRow("second") + wantedPathRow("first")
	runWithStdin(t, server, input, args...).check(t, commandRun{stdout: tsvPathHeader + rows, exit: 1})
	runWithStdin(t, server, input, append(args, "--no-header")...).check(t, commandRun{stdout: rows, exit: 1})
}

func TestShowLines(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":  {ok(standInArchive)},
		"GET " + tsvPathBase + "/path": {ok(answeredPath("answered"))},
	})
	before := "Path:           archive:answered\nDescription:    a\\u{9}b\\u{A}c\nRegistered:     2026-11-24 03:10 UTC\n"
	after := "Attributes:     run=7\nPath measured:  never\n"
	runAgainst(t, server, "show", "archive:answered").check(t, commandRun{stdout: before + after})
}

// The Registered line of an automatic registration, of any method, a
// method it does not know included, says the path is not registered and
// that an inventory analysis keeps its figures.
func TestShowRegistrationMethod(t *testing.T) {
	const automatic = "automatically, by an inventory analysis"
	for method, words := range map[string]string{
		"manual":       "2026-11-24 03:10 UTC",
		"object_count": automatic,
		"parent":       automatic,
		"discovery":    automatic,
	} {
		answer := strings.TrimSuffix(answeredPath("answered"), "}") + `,"registration_method":"` + method + `"}`
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":  {ok(standInArchive)},
			"GET " + tsvPathBase + "/path": {ok(answer)},
		})
		want := "Path:           archive:answered\nDescription:    a\\u{9}b\\u{A}c\nRegistered:     " + words + "\nAttributes:     run=7\nPath measured:  never\n"
		runAgainst(t, server, "show", "archive:answered").check(t, commandRun{stdout: want})
	}
}

// show of a path that is not registered prints the tags it would inherit
// from the nearest registration; for a Bucket path typed without its
// final slash whose folder is a manual registration, as where an object
// shares the folder's name, its first step shows that folder. An
// automatic registration there is no registered folder.
func TestShowUnregisteredPathInheritedTags(t *testing.T) {
	const route = "GET " + tsvPathBase + "/path"
	const details = `{"storage_id":"` + tsvPathID + `","path":"parent/child","nearest_registered_path":`
	const steps = "error: archive:parent/child is not registered\n"
	const register = "  to register it: varve register archive:parent/child\n"
	const nearest = "  nearest registered path: archive:parent\n"
	const folder = "  to show the registered folder: varve show archive:parent/child/\n"
	const tags = "  Tags: project=atlas  (from archive:parent)\n        site=west  (from archive:)\n"
	parent := ok(`{"effective_tags":{"site":{"value":"west","inherited":true,"inherited_from":""},"project":{"value":"atlas","inherited":false}}}`)
	none := refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", details+`"parent"}`)
	manual := ok(`{"path":"parent/child/","registration_method":"manual"}`)
	automatic := ok(`{"path":"parent/child/","registration_method":"parent"}`)
	for _, tc := range []struct {
		name    string
		path    string
		folder  standInAnswer
		answer  standInAnswer
		args    []string
		stderr  string
		queries []string
	}{
		{"inherits", `"parent"`, none, parent, nil, steps + nearest + register + tags, []string{"path=parent%2Fchild", "path=parent%2Fchild%2F", "path=parent"}},
		{"folder", `"parent"`, manual, parent, nil, steps + folder + nearest + register + tags, []string{"path=parent%2Fchild", "path=parent%2Fchild%2F", "path=parent"}},
		{"automatic-folder", `"parent"`, automatic, parent, nil, steps + nearest + register + tags, []string{"path=parent%2Fchild", "path=parent%2Fchild%2F", "path=parent"}},
		{"no-nearest", "null", none, parent, nil, steps + register, []string{"path=parent%2Fchild", "path=parent%2Fchild%2F"}},
		{"read-failed", `"parent"`, none, refusal(http.StatusNotFound, "NOT_FOUND", `{}`), nil, steps + nearest + register, []string{"path=parent%2Fchild", "path=parent%2Fchild%2F", "path=parent"}},
		{"json", `"parent"`, none, parent, []string{"-o", "json"}, "", []string{"path=parent%2Fchild"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure := refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", details+tc.path+"}")
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive": {ok(standInArchive)},
				route:                         {failure, tc.folder, tc.answer},
			})
			got := runAgainst(t, server, append([]string{"show", "archive:parent/child"}, tc.args...)...)
			if tc.name == "json" {
				if !sameJSON(t, got.stderr, failure.body) {
					t.Errorf("stderr = %q, want %s", got.stderr, failure.body)
				}
				got.stderr = ""
			}
			got.check(t, commandRun{stderr: tc.stderr, exit: 1})
			if got := stand.queries(route); !slices.Equal(got, tc.queries) {
				t.Errorf("getPath queries = %q, want %q", got, tc.queries)
			}
		})
	}
}

func TestRefreshInventoryTSV(t *testing.T) {
	const header = "id\tstorage_id\tscope_prefix\tstatus\townership\tin_use\tresult.file_count\tresult.size_bytes\tfinished_at\tresult.coverage\tcreated_at\tlocation\tresult.unsized_files\tresult.unmeasured_entries\n"
	const inventory = `{"id":"` + standInInventoryID + `","storage_id":"` + tsvPathID +
		`","scope_prefix":null,"status":"pending","ownership":"managed","in_use":false,"created_at":"` + tsvPathTime + `","location":"listing"}`
	const finished = `{"id":"` + standInInventoryID + `","storage_id":"` + tsvPathID +
		`","scope_prefix":null,"status":"completed","ownership":"managed","in_use":true,"created_at":"` + tsvPathTime +
		`","finished_at":"` + tsvPathTime + `","location":"listing","result":{"file_count":12,"size_bytes":600,"unsized_files":0,"coverage":"full"}}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                   {ok(standInArchive)},
		"POST " + tsvPathBase + "/path/refresh":         {{http.StatusAccepted, `{"inventory":` + inventory + `}`}},
		"GET /api/v1/inventories/" + standInInventoryID: {ok(finished)},
	})
	prefix := standInInventoryID + "\t" + tsvPathID + "\t\\N\t"
	pending := prefix + "pending\tmanaged\tfalse\t\\N\t\\N\t\\N\t\\N\t" + tsvPathTime + "\tlisting\t\\N\t\\N\n"
	completed := prefix + "completed\tmanaged\ttrue\t12\t600\t" + tsvPathTime + "\tfull\t" + tsvPathTime + "\tlisting\t0\t0\n"
	runAgainst(t, server, "refresh", "archive:", "-o", "tsv", "--no-wait").check(t, commandRun{stdout: header + pending})
	runAgainst(t, server, "refresh", "archive:", "-o", "tsv", "--no-header").check(t, commandRun{stdout: completed})
	if got := stand.queries("GET /api/v1/inventories/" + standInInventoryID); len(got) != 1 {
		t.Errorf("getInventory calls = %d, want 1", len(got))
	}
}
