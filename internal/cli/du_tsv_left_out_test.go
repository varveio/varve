// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

// du -o tsv asks for every child folder, and where the answer still
// leaves some out, as an answer from stored figures of a path larger than
// a read does, it prints the rows it has and fails, so that a script sees
// that rows are missing, with the listing that has every folder.
func TestDuTSVNeverLosesRowsSilently(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	usage := `{"storage_id":"` + id + `","path":"","inventory_id":"` + standInInventoryID + `","observed_at":"2026-11-29T09:06:00.000000000Z","kind":"prefix","coverage":"full",` +
		`"subtree":{"file_count":10,"size_bytes":100},"direct":{"file_count":0,"size_bytes":0},"unregistered":{"file_count":10,"size_bytes":100},"registered":[],"classes":[],"folder_markers":0,"unread_entries":0,` +
		`"children":[{"path":"a/","display_name":"a/","kind":"prefix","subtree":{"file_count":6,"size_bytes":60},"children":[]},{"path":"b/","display_name":"b/","kind":"prefix","subtree":{"file_count":3,"size_bytes":30},"children":[]}],` +
		`"children_left_out":{"folder_count":1,"subtree":{"file_count":1,"size_bytes":10}}}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":          {ok(bucket)},
		"GET /api/v1/storage/" + id:            {ok(bucket)},
		"GET /api/v1/storage/" + id + "/usage": {ok(usage)},
		"GET /api/v1/record":                   {ok(`{"server": {"read_only": false, "features": []}}`)},
	})

	got := runAgainst(t, server, "du", "archive:", "-o", "tsv")
	if lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n"); got.exit != 1 || len(lines) != 4 ||
		got.stderr != "error: archive: has 1 more folder that this answer does not list: its stored figures name the largest\n  to list every folder by name: varve ls --all -o tsv archive:\n" {
		t.Errorf("du -o tsv = %+v, want the header, three rows, and the failure", got)
	}
	asked := false
	for _, sent := range stand.sent {
		if strings.HasSuffix(sent.route, "/usage") {
			asked = strings.Contains(sent.query, "all_children=true")
		}
	}
	if !asked {
		t.Errorf("du -o tsv sent %+v, want all_children=true", stand.sent)
	}

}

// du of a path that the stored figures above it count whole notes it in
// table output, with what lists its folders: registering it, and a count
// where its registration could not store its figures.
func TestDuNotesAPathCountedWhole(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	usage := `{"storage_id":"` + id + `","path":"big/","inventory_id":"` + standInInventoryID + `","observed_at":"2026-11-29T09:06:00.000000000Z","kind":"prefix","coverage":"full","totals_only":true,` +
		`"subtree":{"file_count":10,"size_bytes":100},"direct":null,"unregistered":{"file_count":10,"size_bytes":100},"registered":[],"classes":[],"folder_markers":0,"unread_entries":0,"children":[]}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":          {ok(bucket)},
		"GET /api/v1/storage/" + id:            {ok(bucket)},
		"GET /api/v1/storage/" + id + "/usage": {ok(usage)},
		"GET /api/v1/record":                   {ok(`{"server": {"read_only": false, "features": []}}`)},
		"POST /api/v1/paths/query":             {ok(`{"items":[]}`)},
	})

	got := runAgainst(t, server, "du", "archive:big/")
	want := "note: archive:big/ is counted whole, from the stored figures of the registered path above it: its folders and the files directly in it are not listed\n" +
		"  to list them: varve register archive:big/\n" +
		"  if they are still not listed: varve inventory count archive\n"
	if got.exit != 0 || !strings.Contains(got.stderr, want) {
		t.Errorf("du = %+v, want the note %q", got, want)
	}
}
