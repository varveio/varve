// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strconv"
	"testing"
)

// TestReceiptNamesItsInventory checks that the receipt of register and
// refresh says which inventory a size was read from and when its listing
// ended, and that a live read adds nothing but the size on disk
// (cli.yaml, register's and refresh's `prints`).
func TestReceiptNamesItsInventory(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")

	const (
		bucket    = "bk_d6jc2u0fctc5g3p2m7hg"
		disk      = "fs_d6jc2s8fctc5g3p2m7g0"
		inventory = "inv_d6jf8q0fctc5g3p2m7k0"
		listed    = "2026-11-25T12:23:40.998079000Z"
		at        = "2026-11-24T03:10:00.000000000Z"
	)
	archive := `{"id": "` + bucket + `", "slug": "archive", "kind": "bucket", "reader": "server", "inventory_id": "` + inventory + `"}`
	registration := func(storage, path, observation string) string {
		return `{"storage_id": "` + storage + `", "path": "` + path + `", "registered_at": "` + at + `", "observation": ` + observation + `}`
	}
	fromInventory := func(kind, entry, subtree string) string {
		return `{"source": "inventory", "inventory_id": "` + inventory + `", "observed_at": "` + listed + `", "kind": "` + kind + `", "coverage": "full", "entry": ` + entry + `, "subtree": ` + subtree + `}`
	}
	live := func(size int) string {
		return `{"source": "live", "inventory_id": null, "observed_at": "` + at + `", "kind": "file", "coverage": "full", "subtree": null,
			"entry": {"size_bytes": ` + strconv.Itoa(size) + `, "allocated_bytes": 4096, "last_modified_at": "2026-01-01T00:00:00.000000000Z"}}`
	}
	top := registration(bucket, "top.txt", fromInventory("object", `{"size_bytes": 2000, "allocated_bytes": null, "last_modified_at": "2026-01-01T00:00:00.000000000Z"}`, "null"))
	mixed := registration(bucket, "mixed/", fromInventory("prefix", "null", `{"file_count": 3, "size_bytes": 1053, "allocated_bytes": null, "last_modified_at": "2026-01-01T00:00:00.000000000Z"}`))
	registered := func(registration, source string) string {
		return `{"created": true, "changed": true, "refresh": {"outcome": "succeeded", "source": "` + source + `", "error": null}, "registration": ` + registration + `}`
	}
	refreshed := func(storage, path, registration, source string) string {
		return `{"source": "` + source + `", "target": {"storage_id": "` + storage + `", "path": "` + path + `"}, "registration": ` + registration + `, "updated_count": 1, "unchanged_count": 0, "unchanged": []}`
	}

	from := ", from inventory " + inventory + " of 2026-11-25 12:23 UTC)\n"
	measured := "Registered:     2026-11-24 03:10 UTC\nPath measured:  2026-11-25 12:23 UTC, inventory " + inventory + "\n"
	topFields := "Path:           archive:top.txt\n" + measured +
		"Kind:           object\nCoverage:       full\nSize:           2.0 KiB\nModified:       2026-01-01 00:00 UTC\n"
	mixedFields := "Path:           archive:mixed/\n" + measured +
		"Kind:           prefix\nCoverage:       full\nFiles:          3\nSize:           1.0 KiB\nModified:       2026-01-01 00:00 UTC\n"
	liveFields := func(size string) string {
		return "Path:           disk:msg\nRegistered:     2026-11-24 03:10 UTC\nPath measured:  2026-11-24 03:10 UTC, live\n" +
			"Kind:           file\nCoverage:       full\nOn disk:        4.0 KiB\nSize:           " + size + "\nModified:       2026-01-01 00:00 UTC\n"
	}

	for _, c := range []struct {
		args   []string
		route  string
		answer string
		want   string
	}{
		{[]string{"register", "archive:top.txt"}, "POST /api/v1/storage/" + bucket + "/paths", registered(top, "inventory"),
			"Registered archive:top.txt (2.0 KiB" + from + topFields},
		{[]string{"refresh", "archive:top.txt"}, "POST /api/v1/storage/" + bucket + "/path/refresh", refreshed(bucket, "top.txt", top, "inventory"),
			"Refreshed archive:top.txt (2.0 KiB" + from + topFields},
		{[]string{"register", "archive:mixed/"}, "POST /api/v1/storage/" + bucket + "/paths", registered(mixed, "inventory"),
			"Registered archive:mixed/ (3 files, 1.0 KiB" + from + mixedFields},
		{[]string{"register", "disk:msg"}, "POST /api/v1/storage/" + disk + "/paths", registered(registration(disk, "msg", live(3)), "live"),
			"Registered disk:msg (4.0 KiB on disk)\n" + liveFields("3 B")},
		{[]string{"refresh", "disk:msg"}, "POST /api/v1/storage/" + disk + "/path/refresh", refreshed(disk, "msg", registration(disk, "msg", live(11)), "live"),
			"Refreshed disk:msg (4.0 KiB on disk)\n" + liveFields("11 B")},
	} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive": {ok(archive)},
			"GET /api/v1/storage/disk":    {ok(`{"id": "` + disk + `", "slug": "disk", "kind": "filesystem", "filesystem": {"path": "/srv/disk", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`)},
			c.route:                       {ok(c.answer)},
		})
		runAgainst(t, server, c.args...).check(t, commandRun{stdout: c.want})
	}
}
