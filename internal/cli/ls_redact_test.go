// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// lsRedactBucket is the Bucket a stand-in for ls answers in the tests of
// a typed URI that carries a secret.
const lsRedactBucket = `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "sample", "kind": "bucket", "protocol": "s3", "uri": "s3://fixture-bucket", "inventory_id": "` + standInInventoryID + `", "settings": {"bucket": "fixture-bucket", "region": "us-east-1", "endpoint_url": null, "path_style": false, "profile": null}}`

// lsRedactRoutes is a stand-in for ls on lsRedactBucket whose listing of
// entries and of registered paths each answer the given answers.
func lsRedactRoutes(entries, paths []standInAnswer) map[string][]standInAnswer {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"

	return map[string][]standInAnswer{
		"GET /api/v1/storage":                    {ok(`{"items": [` + lsRedactBucket + `], "total": 1, "next_cursor": null}`)},
		"GET /api/v1/storage/" + id:              {ok(lsRedactBucket)},
		"GET /api/v1/storage/" + id + "/entries": entries,
		"GET /api/v1/storage/" + id + "/paths":   paths,
		"GET /api/v1/storage/" + id + "/usage":   {ok(`{"kind": null, "coverage": "full"}`)},
		"POST /api/v1/paths/query":               {ok(`{"items": [], "total": 0, "next_cursor": null, "groups": {}}`)},
	}
}

// TestLsContentsNotInInventoryOutput checks the missing path diagnosis.
func TestLsContentsNotInInventoryOutput(t *testing.T) {
	absent := standInAnswer{http.StatusBadRequest, `{"error": {"code": "INVALID_PATH", "message": "selected path does not exist", "details": {"path": "missing/", "reason": "not_in_inventory"}, "request_id": null}}`}
	server, _ := serveRoutes(t, lsRedactRoutes([]standInAnswer{absent, absent}, nil))

	got := runAgainst(t, server, "ls", "s3://fixture-bucket/missing/")
	got.check(t, commandRun{
		stderr: "error: no such path in the inventory in use: s3://fixture-bucket/missing/\n",
		exit:   1,
	})
	asJSON := runAgainst(t, server, "ls", "s3://fixture-bucket/missing/", "-o", "json")
	for _, run := range []commandRun{got, asJSON} {
		if run.exit != 1 {
			t.Errorf("unexpected output %+v", run)
		}
	}
}

// TestLsNoRegisteredRedacted: the note that no path is registered under a
// typed URI with a query prints it as displayWord does and gives no
// command that would repeat it; a URI with a credential names no Bucket
// and is refused as displayWord prints it. Nothing in text or JSON echoes
// the secret.
func TestLsNoRegisteredRedacted(t *testing.T) {
	const noPaths = `{"items": [], "next_cursor": null, "total": 0}`

	for _, c := range []struct{ typed, stderr string }{
		{"s3://user:DEMO_TOKEN@fixture-bucket/key", "error: s3://[redacted]@fixture-bucket/key names no Bucket of this record\n"},
	} {
		server, _ := serveRoutes(t, lsRedactRoutes(nil, []standInAnswer{ok(noPaths), ok(noPaths)}))

		got := runAgainst(t, server, "ls", c.typed)
		if got.stdout != "" || got.stderr != c.stderr {
			t.Errorf("%s: %+v, want stderr %q", c.typed, got, c.stderr)
		}
		asJSON := runAgainst(t, server, "ls", c.typed, "-o", "json")
		if strings.Contains(asJSON.stdout+asJSON.stderr, "DEMO_TOKEN") {
			t.Errorf("%s -o json: output %+v echoes the secret", c.typed, asJSON)
		}
	}
}

// TestFieldAfterAngleBracketKept checks a Filesystem description with a path after <.
func TestFieldAfterAngleBracketKept(t *testing.T) {
	disk := testtemp.NewDisk(t)
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	work := `{"id": "` + id + `", "slug": "work", "kind": "filesystem", "settings": {"path": ` + strconv.Quote(disk.Path) + `, "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	description := "cutoff<" + filepath.Join(disk.Path, "a")
	row := `{"storage_id": "` + id + `", "path": "a", "description": ` + strconv.Quote(description) + `, "registered_at": "2026-11-24T03:10:00.000000000Z", "observation": null}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":       {ok(`{"own_machine": ` + standInMachine + `}`)},
		"GET /api/v1/storage":      {ok(`{"items": [` + work + `], "total": 1, "next_cursor": null}`)},
		"POST /api/v1/paths/query": {ok(`{"items": [` + row + `], "total": 1, "next_cursor": null, "groups": {}}`)},
	})

	got := runAgainst(t, server, "find", disk.Address.String()+"/a", "-o", "wide")
	if got.exit != 0 || !strings.Contains(got.stdout, description) {
		t.Errorf("find = %+v, want exit 0, the description %q", got, description)
	}
}

func TestSortedLsPathCells(t *testing.T) {
	const typed = "s3://fixture-bucket/key/"
	const path = "key/why?\t\u202enot"
	for _, contents := range []bool{false, true} {
		var entries, paths []standInAnswer
		args := []string{"paths", typed, "--nearest", "--sort", "tags", "--fields", "path"}
		row := fmt.Sprintf("%q", path)
		if contents {
			args = []string{"ls", typed, "--sort", "tags", "--fields", "path"}
			entries = []standInAnswer{ok(`{"items":[{"display_name":"why?","path":` + row + `,"kind":"object"}],"next_cursor":null,"total":1,"listing":{"source":"inventory","coverage":"full","observed_at":"2026-11-24T03:10:00Z"}}`)}
		} else {
			paths = []standInAnswer{ok(`{"items":[{"storage_id":"bk_d6jc2u0fctc5g3p2m7hg","path":` + row + `,"registered_at":"2026-11-24T03:10:00Z"}],"next_cursor":null,"total":1}`)}
		}
		server, _ := serveRoutes(t, lsRedactRoutes(entries, paths))
		human := runAgainst(t, server, args...)
		if human.exit != 0 || !strings.Contains(human.stdout, `key/why?\u{9}\u{202E}not`) {
			t.Errorf("sorted PATH with contents=%v = %+v, want an escaped cell", contents, human)
		}
		tsv := runAgainst(t, server, append(args, "-o", "tsv")...)
		if tsv.exit != 0 || tsv.stdout != "path\nkey/why?\\t\u202enot\n" {
			t.Errorf("sorted TSV PATH with contents=%v = %+v, want exact spelling with an escaped tab", contents, tsv)
		}
	}
}

func TestLsChildPathOutputs(t *testing.T) {
	const (
		id     = "bk_d6jc2u0fctc5g3p2m7hg"
		parent = "s3://fixture-bucket/key/"
		child  = `"key/why?\tnot"`
	)
	paths := `{"items": [{"storage_id": "` + id + `", "path": ` + child + `, "registered_at": "2026-11-24T03:10:00Z"}], "next_cursor": null, "total": 1}`
	entries := `{"items": [{"display_name": "why?\tnot", "path": ` + child + `, "kind": "object"}], "next_cursor": null, "total": 1, "listing": {"source": "inventory", "coverage": "full", "observed_at": "2026-11-24T03:10:00Z"}}`
	server, _ := serveRoutes(t, lsRedactRoutes([]standInAnswer{ok(entries)}, []standInAnswer{ok(paths)}))

	for _, args := range [][]string{{"paths", "--nearest", parent}, {"ls", parent}} {
		wide := runAgainst(t, server, append(args, "-o", "wide")...)
		const typeAs = `$'sample:key/why?\tnot'`
		if wide.exit != 0 || (formsToType && (!strings.Contains(wide.stdout, "TYPE AS") || !strings.Contains(wide.stdout, typeAs))) {
			t.Errorf("%q wide: exit %d, stdout %q, want TYPE AS %q", args, wide.exit, wide.stdout, typeAs)
		}

		asJSON := runAgainst(t, server, append(args, "-o", "json")...)
		if asJSON.exit != 0 || !strings.Contains(asJSON.stdout, `"path": `+child) {
			t.Errorf("%q JSON: exit %d, stdout %q, want path %s", args, asJSON.exit, asJSON.stdout, child)
		}
	}
}
