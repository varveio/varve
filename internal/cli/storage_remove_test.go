// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

// TestStorageRemove checks the request storage remove sends for each
// spelling of --force, and the receipt of a listing kept in place and a
// marker left on the disk.
func TestStorageRemove(t *testing.T) {
	const deleteRoute = "DELETE /api/v1/storage/work"
	const removed = `{"storage": ` + standInWork + `, "path_count": 2, "inventory_count": 1, "in_place_inventory_locations": ["s3://listings/work/"], "marker_path": "/mnt/work/.varve-marker"}`

	cases := []struct {
		name  string
		flags []string
		sent  string
	}{
		{"without --force", nil, deleteRoute},
		{"with --force", []string{"--force"}, deleteRoute + "?force=true"},
		{"with --force=false", []string{"--force=false"}, deleteRoute},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{deleteRoute: {ok(removed)}})
			args := append([]string{"storage", "remove", "work"}, c.flags...)
			runAgainst(t, server, args...).check(t, commandRun{
				stdout: "Removed Filesystem work\n" +
					"  2 registered paths\n" +
					"  1 inventory\n" +
					"  left where it is: s3://listings/work/\n" +
					"  marker left at: /mnt/work/.varve-marker\n" +
					"  remove that file before adding the disk again\n",
			})
			sameWrites(t, stand, c.sent)
		})
	}
}
