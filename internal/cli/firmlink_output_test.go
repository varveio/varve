// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"testing"
)

// TestFirmlinkFolderSpelling prints a firmlink's own folder, /Users on a
// Mac's Data volume that has no slug, as its machine path with no trailing
// /, in du's table and wide and in summary's header, which a pipe receives
// as a terminal shows them; tsv and json have the volume's path, Users, as
// they had before du changed.
func TestFirmlinkFolderSpelling(t *testing.T) {
	run := firmlinkFolderStandIn(t, "Users")
	tsvRow := "\t2\t3072\t\\N\t2026-11-29T09:00:00.000000000Z\t8192\tfull\t\\N\t\\N\t\\N\t0\t0\n"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"du", "mac:/Users", "--depth", "1"}, "Inventory as of 2026-11-29 09:00 UTC · @AGE@\n" +
			"PATH        FILES  ON DISK\n" +
			"mac:/Users      2  8.0 KiB\n" +
			"dana            2  8.0 KiB\n"},
		{[]string{"du", "mac:/Users", "--depth", "1", "-o", "wide"}, "Inventory as of 2026-11-29 09:00 UTC · @AGE@\n" +
			"PATH        FILES  ON DISK     SIZE  COVERAGE  UNPRICED\n" +
			"mac:/Users      2  8.0 KiB  3.0 KiB  full      \n" +
			"dana            2  8.0 KiB  3.0 KiB  full      \n"},
		{[]string{"summary", "mac:/Users"}, "Inventory as of 2026-11-29 09:00 UTC · @AGE@\n" +
			"mac:/Users  2 files · 3.0 KiB\n" +
			"  No layout repeats here.\n" +
			"  All 2 files are directly in this folder, in no folder under it.\n"},
		{[]string{"du", "mac:/Users", "--depth", "1", "-o", "tsv"}, "storage_id\tpath\tfile_count\tsize_bytes\tmonthly_usd\tobserved_at\tallocated_bytes\tcoverage\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\n" +
			"fs_d6jc2s8fctc5g3p2m7g0\tUsers" + tsvRow +
			"fs_d6jc2s8fctc5g3p2m7g0\tUsers/dana" + tsvRow},
		{[]string{"du", "mac:/Users", "--depth", "1", "-o", "json"}, `{
  "storage_id": "fs_d6jc2s8fctc5g3p2m7g0",
  "path": "Users",
  "kind": "directory",
  "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0",
  "observed_at": "2026-11-29T09:00:00.000000000Z",
  "coverage": "full",
  "subtree": {
    "file_count": 2,
    "size_bytes": 3072,
    "allocated_bytes": 8192
  },
  "children": [
    {
      "path": "Users/dana",
      "display_name": "dana",
      "kind": "directory",
      "subtree": {
        "file_count": 2,
        "size_bytes": 3072,
        "allocated_bytes": 8192
      }
    }
  ],
  "classes": [],
  "registered": []
}
`},
		{[]string{"summary", "mac:/Users", "-o", "tsv"}, "template\tfile_count\tsize_bytes\texample\tunsized_files\tallocated_bytes\n"},
		{[]string{"summary", "mac:/Users", "-o", "json"}, `{
  "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0",
  "path": "Users",
  "observed_at": "2026-11-29T09:00:00.000000000Z",
  "coverage": "full",
  "subtree": {
    "file_count": 2,
    "size_bytes": 3072,
    "allocated_bytes": 8192
  },
  "direct": {
    "file_count": 2,
    "size_bytes": 3072,
    "allocated_bytes": 8192
  },
  "covered": {
    "file_count": 0,
    "size_bytes": 0
  },
  "outside": {
    "file_count": 0,
    "size_bytes": 0
  },
  "descriptors": {
    "file_count": 0,
    "size_bytes": 0
  },
  "sampled_file_count": 0,
  "candidate_count": 0,
  "caps": [],
  "rows": [],
  "abstained": false
}
`},
	} {
		got := run(c.args...)
		if got.exit != 0 || got.stderr != "" || got.stdout != withInventoryAge(c.want, got.stdout) {
			t.Errorf("%v: exit %d, stderr %q, stdout:\n%s\nwant:\n%s", c.args, got.exit, got.stderr, got.stdout, c.want)
		}
	}
}

// TestFirmlinkFolderStep spells the firmlink's own folder, in du's step
// for a missing path under /Library, as mac:/Library in table output
// and mac:/Library/ in TSV output.
func TestFirmlinkFolderStep(t *testing.T) {
	run := firmlinkFolderStandIn(t, "Library/missing")
	refused := "error: no such path in this inventory: mac:/Library/missing\n  to see what is there: varve ls "
	for _, c := range []struct {
		format, stdout, stderr string
	}{
		{"table", "Inventory as of 2026-11-29 09:00 UTC · @AGE@\n", refused + "mac:/Library\n"},
		{"tsv", "storage_id\tpath\tfile_count\tsize_bytes\tmonthly_usd\tobserved_at\tallocated_bytes\tcoverage\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\n", refused + "mac:/Library/\n"},
	} {
		got := run("du", "mac:/Library/missing", "-o", c.format)
		if got.exit == 0 || got.stdout != withInventoryAge(c.stdout, got.stdout) || got.stderr != c.stderr {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want %q and %q", c.format, got.exit, got.stdout, got.stderr, c.stdout, c.stderr)
		}
	}
}

// TestFirmlinkFolderShow prints the registered firmlink folder's Path in
// show as every command but du and summary spells it, with its trailing /.
func TestFirmlinkFolderShow(t *testing.T) {
	run := firmlinkFolderStandIn(t, "Users")
	want := "Path:           mac:/Users/\nRegistered:     2026-11-29 09:00 UTC\nPath measured:  never\n"
	if got := run("show", "mac:/Users"); got.exit != 0 || got.stderr != "" || got.stdout != want {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", got.exit, got.stderr, got.stdout, want)
	}
}

// firmlinkFolderStandIn serves the Data volume of a Mac, a Filesystem
// with no slug that maps /Users to Users and /Library to Library. It serves
// show and summary for Users, and du for either Users or a path absent from
// the complete inventory.
func firmlinkFolderStandIn(t *testing.T, path string) func(args ...string) commandRun {
	usePOSIXTargetGrammar(t)
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")

	const (
		dataID    = "fs_d6jc2s8fctc5g3p2m7g0"
		machineID = "mch_d6jc2rofctc5g3p2m7f0"
		listed    = "2026-11-29T09:00:00.000000000Z"
	)
	machine := `{"id": "` + machineID + `", "slug": "mac"}`
	data := `{"id": "` + dataID + `", "slug": null, "kind": "filesystem", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "settings": {"path": "/System/Volumes/Data", "machine_id": "` + machineID + `",
		"boot_volume_group": {"firmlinks": [{"machine_path": "/Users", "filesystem_path": "Users"}, {"machine_path": "/Library", "filesystem_path": "Library"}]}}}`
	measure := `{"file_count": 2, "size_bytes": 3072, "allocated_bytes": 8192}`
	usage := `{"storage_id": "` + dataID + `", "path": "Users", "kind": "directory", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "observed_at": "` + listed + `", "coverage": "full", "subtree": ` + measure + `,
		"children": [{"path": "Users/dana", "display_name": "dana", "kind": "directory", "subtree": ` + measure + `}], "classes": [], "registered": []}`
	if path != "Users" {
		usage = `{"storage_id": "` + dataID + `", "path": "` + path + `", "kind": null, "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "observed_at": "` + listed + `", "coverage": "full",
		"subtree": {"file_count": 0, "size_bytes": 0, "allocated_bytes": 0}, "children": [], "classes": [], "registered": []}`
	}
	summary := `{"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "path": "Users", "observed_at": "` + listed + `", "coverage": "full", "subtree": ` + measure + `, "direct": ` + measure + `, "covered": {"file_count": 0, "size_bytes": 0}, "outside": {"file_count": 0, "size_bytes": 0},
		"descriptors": {"file_count": 0, "size_bytes": 0}, "sampled_file_count": 0, "candidate_count": 0, "caps": [], "rows": [], "abstained": false}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":                               {ok(`{"own_machine": ` + machine + `}`)},
		"GET /api/v1/machines":                             {ok(`{"items": [` + machine + `], "total": 1, "next_cursor": null}`)},
		"GET /api/v1/machines/mac":                         {ok(machine)},
		"GET /api/v1/machines/" + machineID:                {ok(machine)},
		"GET /api/v1/storage/mac":                          {refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "mac"}`)},
		"GET /api/v1/storage":                              {ok(`{"items": [` + data + `], "total": 1, "next_cursor": null}`)},
		"GET /api/v1/storage/" + dataID:                    {ok(data)},
		"GET /api/v1/storage/" + dataID + "/usage":         {ok(usage)},
		"GET /api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0": {ok(`{"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "completed", "result": {"coverage": "full", "file_count": 2, "listing_finished_at": "` + listed + `"}}`)},
		"GET /api/v1/storage/" + dataID + "/file-patterns": {ok(summary)},
		"GET /api/v1/storage/" + dataID + "/path":          {ok(`{"storage_id": "` + dataID + `", "path": "Users", "registered_at": "` + listed + `"}`)},
		"POST /api/v1/paths/query":                         {ok(`{"items": [], "next_cursor": null, "total": 0}`)},
	})

	return func(args ...string) commandRun { return runAgainst(t, server, args...) }
}
