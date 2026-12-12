// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

func TestLsProjectedColumns(t *testing.T) {
	const paths = `{"items":[{"storage_id":"fs_d6jc2s8fctc5g3p2m7g0","path":"runs"}],"next_cursor":null,"total":1}`
	const entries = `{"items":[{"path":"runs/report","display_name":"report","kind":"file","entry":{"size_bytes":7}}],"next_cursor":null,"total":1,"listing":{"source":"live","coverage":"full"},"warnings":[]}`
	for _, tc := range []struct {
		name, answer, want string
		args               []string
	}{
		{"contents", entries, "path\tsize_bytes\tregistered_at\nruns/report\t7\t\\N\n", []string{"ls", "--live", "--all", "--fields", "path,size_bytes", "--add-field", "size_bytes,registered_at", "--add-field", "registered_at"}},
		{"registered", paths, "path\tstorage_id\tfile_count\nruns\tfs_d6jc2s8fctc5g3p2m7g0\t\\N\n", []string{"paths", "--nearest", "--fields", "path,storage_id,file_count"}},
		{"table", paths, "PATH\nwork:runs\n", []string{"paths", "--nearest", "-o", "table", "--fields", "path"}},
		{"append-wide-column", paths, "PATH       KIND  FILES  ON DISK  REFRESHED  DESCRIPTION\nwork:runs  —         —        —  never      \n", []string{"paths", "--nearest", "-o", "table", "--add-field", "description"}},
		{"appended", paths, "runs\n", []string{"paths", "--nearest", "--fields", "path", "--add-field", "path", "--no-header"}},
		{"every path", paths, "PATH       DESCRIPTION\nwork:runs  \n", []string{"paths", "-o", "table", "--fields", "path,description"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []string
			server := listingServer(t, tc.answer, &sent)
			args := append(append(tc.args[:1:1], "work:", "-o", "tsv", "--endpoint", server.URL), tc.args[1:]...)
			stdout, stderr, exit := runCommand(t, args)
			if exit != 0 || stderr != "" || stdout != tc.want {
				t.Fatalf("exit %d, stderr %q, stdout %q, want %q", exit, stderr, stdout, tc.want)
			}
		})
	}
}

func TestLsProjectionValidation(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ls", "--fields", "path,"}, "fields must not be blank"},
		{[]string{"paths", "--nearest", "--fields", "fs_id"}, `unknown field "fs_id"`},
		{[]string{"paths", "--nearest", "--fields", "issue"}, `unknown field "issue"`},
		{[]string{"paths", "--nearest", "--fields", "storage_id,storage_id"}, `duplicate field "storage_id"`},
		{[]string{"paths", "--fields", "attributes"}, `unknown field "attributes"`},
		{[]string{"paths", "--add-field", "path", "-o", "json"}, "--add-field cannot be used with -o json"},
		{[]string{"ls", "--fields", "path", "-o", "json"}, "--fields cannot be used with -o json"},
	} {
		var sent []string
		server := listingServer(t, noPaths, &sent)
		args := append(append(tc.args[:1:1], "work:", "--endpoint", server.URL), tc.args[1:]...)
		stdout, stderr, exit := runCommand(t, args)
		if exit != 2 || stdout != "" || !strings.Contains(stderr, tc.want) || len(sent) != 0 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q, requests %v, want %q", tc.args, exit, stdout, stderr, sent, tc.want)
		}
	}
}

func TestLsUnknownFieldListsTheFieldsInColumnOrder(t *testing.T) {
	var sent []string
	server := listingServer(t, noPaths, &sent)
	_, stderr, exit := runCommand(t, []string{"ls", "work:", "--endpoint", server.URL, "--fields", "name,size"})
	want := `error: unknown field "name"; the fields are display_name, kind, file_count, size_bytes, ` +
		"last_modified_at, registered_at, allocated_bytes, issue, path, unsized_files, unmeasured_entries\n" +
		"  see: varve ls --help\n"
	if exit != 2 || stderr != want {
		t.Errorf("exit %d, stderr %q, want 2 and %q", exit, stderr, want)
	}
}

func TestLsProjectedContentsPathIsSafeForTerminal(t *testing.T) {
	const typed = "s3://fixture-bucket/key/"
	const entries = `{"items":[{"display_name":"why","path":"key/why\t\u202E","kind":"object"}],"next_cursor":null,"total":1,"listing":{"source":"inventory","coverage":"full","observed_at":"2026-11-24T03:10:00Z"}}`
	server, _ := serveRoutes(t, lsRedactRoutes([]standInAnswer{ok(entries)}, nil))
	got := runAgainst(t, server, "ls", typed, "--fields", "path")
	const want = "Inventory as of 2026-11-24 03:10 UTC · @AGE@\nPATH\n" + `key/why\u{9}\u{202E}` + "\n"
	if got.exit != 0 || got.stdout != withInventoryAge(want, got.stdout) {
		t.Fatalf("exit %d, stderr %q, stdout %q, want %q", got.exit, got.stderr, got.stdout, want)
	}
}
