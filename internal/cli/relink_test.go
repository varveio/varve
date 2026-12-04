// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"strings"
	"testing"
)

// TestRelinkRefusals checks what relink prints for its own refusals: SRC
// and DST in different storages is a mistake of the command line, found by
// the reads that resolve them and sending no relink, and the root and a
// registered DST are the server's refusals in relink's words.
func TestRelinkRefusals(t *testing.T) {
	const relinkRoute = "POST /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/path/relink"

	t.Run("different storages", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work":    {ok(standInWork)},
			"GET /api/v1/storage/archive": {ok(standInArchive)},
		})
		runAgainst(t, server, "relink", "work:atlas", "archive:atlas/").check(t, commandRun{
			stderr: "error: SRC and DST are in different storages: relink keeps a path in its storage\n  see: varve relink --help\n",
			exit:   2,
		})
		sameWrites(t, stand)
	})

	t.Run("the root", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work": {ok(standInWork)},
			relinkRoute:                {refusal(http.StatusConflict, "PATH_IS_ROOT", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0"}`)},
		})
		runAgainst(t, server, "relink", "work:", "work:atlas").check(t, commandRun{
			stderr: "error: work: is the root of work and is not relinked\n",
			exit:   1,
		})
	})

	t.Run("a registered DST", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work": {ok(standInWork)},
			relinkRoute: {refusal(http.StatusConflict, "PATH_ALREADY_REGISTERED",
				`{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas/2026/runs", "to_path": "atlas/2026"}`)},
		})
		runAgainst(t, server, "relink", "work:atlas/old", "work:atlas/2026").check(t, commandRun{
			stderr: "error: work:atlas/2026/runs is registered already\n  to see the registration: varve show work:atlas/2026/runs\n",
			exit:   1,
		})
		sameWrites(t, stand, relinkRoute+`?path=atlas%2Fold {"to_path":"atlas/2026"}`)
	})
}

func TestRelinkNamesUnsignedMissingSource(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.Replace(lsRedactBucket, `"sample"`, `"kept"`, 1)
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/kept": {ok(bucket)},
		"GET /api/v1/storage":      {ok(`{"items":[` + bucket + `],"total":1,"next_cursor":null}`)},
		"POST /api/v1/storage/" + id + "/path/relink": {{
			status: http.StatusNotFound,
			body:   `{"error":{"code":"PATH_NOT_REGISTERED","message":"source is not registered in ` + id + `","details":{"storage_id":"` + id + `","path":"source","nearest_registered_path":""},"request_id":null}}`,
		}},
	})
	args := []string{"relink", "kept:source", "s3://fixture-bucket/dest/source"}

	runAgainst(t, server, args...).check(t, commandRun{
		exit: 1,
		stderr: "error: kept:source is not registered\n" +
			"  nearest registered path: kept:\n" +
			"  to register it: varve register kept:source\n",
	})
	runAgainst(t, server, append(args, "-o", "json")...).check(t, commandRun{
		exit: 1,
		stderr: `{
  "error": {
    "code": "PATH_NOT_REGISTERED",
    "details": {
      "nearest_registered_path": "",
      "path": "source",
      "storage_id": "` + id + `"
    },
    "message": "source is not registered in ` + id + `",
    "request_id": null
  }
}
`,
	})

	const write = "POST /api/v1/storage/" + id + `/path/relink?path=source {"to_path":"dest/source"}`
	sameWrites(t, stand, write, write)
}

func TestRelinkReceiptPrintsMovedPaths(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	routes := lsRedactRoutes(nil, nil)
	routes["POST /api/v1/storage/"+id+"/path/relink"] = []standInAnswer{ok(`{"paths": [
		{"from_path": "demo", "registration": {"storage_id": "` + id + `", "path": "edition?revision=2"}},
		{"from_path": "demo/runs", "registration": {"storage_id": "` + id + `", "path": "edition?revision=2/runs"}}
	]}`)}
	server, stand := serveRoutes(t, routes)

	runAgainst(t, server, "relink", "s3://fixture-bucket/demo", "s3://fixture-bucket/edition?revision=2").check(t, commandRun{
		stdout: "Relinked sample:demo to sample:edition?revision=2\n" +
			"Relinked sample:demo/runs to sample:edition?revision=2/runs\n",
	})
	sameWrites(t, stand, "POST /api/v1/storage/"+id+`/path/relink?path=demo {"to_path":"edition?revision=2"}`)
}
