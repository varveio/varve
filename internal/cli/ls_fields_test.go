// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

// TestListColumns checks the columns ls and paths print: the default ones
// of each format, those --fields and --add-field choose, in the order
// given and each once, the cell of a figure the answer does not have (\N
// in TSV, — in a table), and a hostile path escaped in each format, sorted
// or not.
func TestListColumns(t *testing.T) {
	const registered = `{"items":[{"storage_id":"fs_d6jc2s8fctc5g3p2m7g0","path":"runs"}],"next_cursor":null,"total":1}`
	const contents = `{"items":[{"path":"runs/report","display_name":"report","kind":"file","entry":{"size_bytes":7}}],"next_cursor":null,"total":1,"listing":{"source":"live","coverage":"full"},"warnings":[]}`
	const folder = `{"items":[{"display_name":"atlas","kind":"directory"}],"next_cursor":null,"total":1,"listing":{"source":"live","coverage":"full"},"warnings":[]}`
	const unmeasured = `{"items":[{"path":"child","display_name":"child","kind":"directory","issue":"entry_error","entry":null,"subtree":null}],"next_cursor":null,"total":1,"listing":{"source":"live","coverage":"full"},"warnings":[]}`

	// A path in a Bucket with a tab and a bidirectional control in it,
	// listed under a typed URI.
	const typed = "s3://fixture-bucket/key/"
	const hostile = `"key/why?\t\u202enot"`
	hostilePaths := lsRedactRoutes(nil, []standInAnswer{ok(`{"items":[{"storage_id":"bk_d6jc2u0fctc5g3p2m7hg","path":` + hostile + `,"registered_at":"2026-11-24T03:10:00Z"}],"next_cursor":null,"total":1}`)})
	hostileEntries := lsRedactRoutes([]standInAnswer{ok(`{"items":[{"display_name":"why?","path":` + hostile + `,"kind":"object"}],"next_cursor":null,"total":1,"listing":{"source":"inventory","coverage":"full","observed_at":"2026-11-24T03:10:00Z"}}`)}, nil)

	// The note under a table whose PATH cannot be typed as printed says
	// where the form to type is, which is not printed on Windows.
	untyped := "note: 1 path cannot be typed as printed; -o wide has the form to type\n"
	if !thisHost().formsToType() {
		untyped = "note: 1 path cannot be typed as printed; -o json has the exact path\n"
	}

	for _, tc := range []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string
		want   string
		stderr string
	}{
		{"nearest table", workRoutes(registered), []string{"paths", "work:", "--nearest"},
			"PATH       KIND  FILES  ON DISK  REFRESHED\nwork:runs  —         —        —  never\n", ""},
		{"nearest wide", workRoutes(registered), []string{"paths", "work:", "--nearest", "-o", "wide"},
			"PATH       KIND  FILES  ON DISK  REFRESHED  SIZE  MODIFIED  COVERAGE  REGISTERED   TAGS  DESCRIPTION\n" +
				"work:runs  —         —        —  never         —  —         —         106751d ago        \n", ""},
		{"nearest tsv", workRoutes(registered), []string{"paths", "work:", "--nearest", "-o", "tsv"},
			"storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tattributes\tunsized_files\tunmeasured_entries\n" +
				"fs_d6jc2s8fctc5g3p2m7g0\truns\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t0001-01-01T00:00:00.000000000Z\t\\N\t\\N\t{}\t\\N\t\\N\n", ""},
		{"contents table", workRoutes(folder), []string{"ls", "work:", "--live"},
			"Listed live at 00:00 UTC · one level\nFor folder totals: varve du work:\n" +
				"NAME   KIND       FILES  ON DISK  MODIFIED  REGISTERED\n" +
				"atlas  directory      —        —  —         \n", ""},
		{"contents fields", workRoutes(contents), []string{"ls", "work:", "--live", "--all", "-o", "tsv", "--fields", "path,size_bytes", "--add-field", "size_bytes,registered_at", "--add-field", "registered_at"},
			"path\tsize_bytes\tregistered_at\nruns/report\t7\t\\N\n", ""},
		{"nearest fields", workRoutes(registered), []string{"paths", "work:", "--nearest", "-o", "tsv", "--fields", "path,storage_id,file_count"},
			"path\tstorage_id\tfile_count\nruns\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\n", ""},
		{"nearest fields table", workRoutes(registered), []string{"paths", "work:", "--nearest", "--fields", "path"},
			"PATH\nwork:runs\n", ""},
		{"nearest wide field added to table", workRoutes(registered), []string{"paths", "work:", "--nearest", "--add-field", "description"},
			"PATH       KIND  FILES  ON DISK  REFRESHED  DESCRIPTION\nwork:runs  —         —        —  never      \n", ""},
		{"nearest field added twice", workRoutes(registered), []string{"paths", "work:", "--nearest", "-o", "tsv", "--fields", "path", "--add-field", "path", "--no-header"},
			"runs\n", ""},
		{"query fields table", workRoutes(registered), []string{"paths", "work:", "--fields", "path,description"},
			"PATH       DESCRIPTION\nwork:runs  \n", ""},
		{"query unknown count tsv", workRoutes(registered), []string{"paths", "work:", "--fields", "unmeasured_entries", "-o", "tsv"},
			"unmeasured_entries\n\\N\n", ""},
		{"nearest unknown count table", workRoutes(registered), []string{"paths", "work:", "--nearest", "--fields", "unsized_files"},
			"UNSIZED\n—\n", ""},
		{"nearest unknown count wide", workRoutes(registered), []string{"paths", "work:", "--nearest", "--fields", "unmeasured_entries", "-o", "wide"},
			"UNMEASURED\n—\n", ""},
		{"contents unknown count tsv", workRoutes(unmeasured), []string{"ls", "work:", "--fields", "unsized_files", "-o", "tsv"},
			"unsized_files\n\\N\n", ""},
		{"hostile contents path", hostileEntries, []string{"ls", typed, "--fields", "path"},
			"Inventory as of 2026-11-24 03:10 UTC · @AGE@\nPATH\n" + `key/why?\u{9}\u{202E}not` + "\n", untyped},
		{"hostile sorted contents path", hostileEntries, []string{"ls", typed, "--sort", "tags", "--fields", "path"},
			"Inventory as of 2026-11-24 03:10 UTC · @AGE@\nPATH\n" + `key/why?\u{9}\u{202E}not` + "\n", untyped},
		{"hostile sorted contents path tsv", hostileEntries, []string{"ls", typed, "--sort", "tags", "--fields", "path", "-o", "tsv"},
			"path\nkey/why?\\t\u202enot\n", ""},
		{"hostile sorted registered path", hostilePaths, []string{"paths", typed, "--nearest", "--sort", "tags", "--fields", "path"},
			"PATH\n" + `sample:key/why?\u{9}\u{202E}not` + "\n", untyped},
		{"hostile sorted registered path tsv", hostilePaths, []string{"paths", typed, "--nearest", "--sort", "tags", "--fields", "path", "-o", "tsv"},
			"path\nkey/why?\\t\u202enot\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, tc.routes)
			got := runAgainst(t, server, tc.args...)
			got.check(t, commandRun{stdout: withInventoryAge(tc.want, got.stdout), stderr: tc.stderr})
		})
	}
}

// TestListColumnRefusals checks that a --fields or --add-field the list
// cannot print is a mistake of the command line, refused before any
// request.
func TestListColumnRefusals(t *testing.T) {
	// The fields of paths --nearest; paths without it has no attributes.
	const pathFields = "storage_id, path, kind, file_count, size_bytes, observed_at, allocated_bytes, last_modified_at, coverage, registered_at, tags, description, attributes, unsized_files, unmeasured_entries"
	jsonMistake := func(message string) string {
		return "{\n  \"error\": {\n    \"code\": \"INVALID_REQUEST\",\n    \"details\": {},\n    \"message\": \"" + message + "\",\n    \"request_id\": null\n  }\n}\n"
	}
	for _, tc := range []struct {
		args   []string
		stderr string
	}{
		{[]string{"ls", "work:", "--fields", "path,"}, "error: fields must not be blank\n  see: varve ls --help\n"},
		{[]string{"ls", "work:", "--fields", "name,size"}, `error: unknown field "name"; the fields are display_name, kind, file_count, size_bytes, ` +
			"last_modified_at, registered_at, allocated_bytes, issue, path, unsized_files, unmeasured_entries\n" +
			"  see: varve ls --help\n"},
		{[]string{"ls", "work:", "--fields", "path", "-o", "json"}, jsonMistake("--fields cannot be used with -o json")},
		{[]string{"paths", "work:", "--nearest", "--fields", "fs_id"}, `error: unknown field "fs_id"; the fields are ` + pathFields + "\n  see: varve paths --help\n"},
		{[]string{"paths", "work:", "--nearest", "--fields", "issue"}, `error: unknown field "issue"; the fields are ` + pathFields + "\n  see: varve paths --help\n"},
		{[]string{"paths", "work:", "--nearest", "--fields", "storage_id,storage_id"}, "error: duplicate field \"storage_id\"\n  see: varve paths --help\n"},
		{[]string{"paths", "work:", "--fields", "attributes"}, `error: unknown field "attributes"; the fields are ` + strings.Replace(pathFields, " attributes,", "", 1) + "\n  see: varve paths --help\n"},
		{[]string{"paths", "work:", "--add-field", "path", "-o", "json"}, jsonMistake("--add-field cannot be used with -o json")},
	} {
		server, stand := serveRoutes(t, workRoutes(noPaths))
		runAgainst(t, server, tc.args...).check(t, commandRun{stderr: tc.stderr, exit: 2})
		stand.mu.Lock()
		sent := stand.sent
		stand.mu.Unlock()
		if len(sent) != 0 {
			t.Errorf("%v: sent %v, want no request", tc.args, sent)
		}
	}
}
