// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"testing"
)

// TestRelink checks what relink sends and prints: a line per path moved,
// each as its new address prints it. SRC and DST in different storages
// is a mistake of the command line, found by the reads that resolve them,
// that sends no relink; the root, a registered DST and an SRC that is not
// registered are the server's refusals in relink's words, the last with
// the nearest registered path as an address even where SRC was typed as an
// unsigned URI. JSON prints the server's refusal as it sent it.
func TestRelink(t *testing.T) {
	const (
		work         = "POST /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/path/relink"
		bucket       = "POST /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path/relink"
		notInBucket  = `{"error":{"code":"PATH_NOT_REGISTERED","message":"source is not registered in bk_d6jc2u0fctc5g3p2m7hg","details":{"storage_id":"bk_d6jc2u0fctc5g3p2m7hg","path":"source","nearest_registered_path":""},"request_id":null}}`
		sourceWrite  = bucket + `?path=source {"to_path":"dest/source"}`
		sourceJSON   = "{\n  \"error\": {\n    \"code\": \"PATH_NOT_REGISTERED\",\n    \"details\": {\n      \"nearest_registered_path\": \"\",\n      \"path\": \"source\",\n      \"storage_id\": \"bk_d6jc2u0fctc5g3p2m7hg\"\n    },\n    \"message\": \"source is not registered in bk_d6jc2u0fctc5g3p2m7hg\",\n    \"request_id\": null\n  }\n}\n"
		sourceRefuse = "error: sample:source is not registered\n  nearest registered path: sample:\n  to register it: varve register sample:source\n"
	)
	moved := ok(`{"paths": [
		{"from_path": "demo", "registration": {"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "edition?revision=2"}},
		{"from_path": "demo/runs", "registration": {"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "edition?revision=2/runs"}}
	]}`)

	for _, tc := range []struct {
		name   string
		args   []string
		route  string
		answer standInAnswer
		want   commandRun
		writes []string
	}{
		{"different storages", []string{"relink", "work:atlas", "archive:atlas/"}, "", standInAnswer{},
			commandRun{stderr: "error: SRC and DST are in different storages: relink keeps a path in its storage\n  see: varve relink --help\n", exit: exitUsage}, nil},
		{"the root", []string{"relink", "work:", "work:atlas"}, work,
			refusal(http.StatusConflict, "PATH_IS_ROOT", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0"}`),
			commandRun{stderr: "error: work: is the root of work and is not relinked\n", exit: exitFailure},
			[]string{work + `?path= {"to_path":"atlas"}`}},
		{"a registered DST", []string{"relink", "work:atlas/old", "work:atlas/2026"}, work,
			refusal(http.StatusConflict, "PATH_ALREADY_REGISTERED", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas/2026/runs", "to_path": "atlas/2026"}`),
			commandRun{stderr: "error: work:atlas/2026/runs is registered already\n  to see the registration: varve show work:atlas/2026/runs\n", exit: exitFailure},
			[]string{work + `?path=atlas%2Fold {"to_path":"atlas/2026"}`}},
		{"an SRC not registered, typed as an unsigned URI", []string{"relink", "sample:source", "s3://fixture-bucket/dest/source"}, bucket,
			standInAnswer{http.StatusNotFound, notInBucket}, commandRun{stderr: sourceRefuse, exit: exitFailure}, []string{sourceWrite}},
		{"an SRC not registered, JSON", []string{"relink", "sample:source", "s3://fixture-bucket/dest/source", "-o", "json"}, bucket,
			standInAnswer{http.StatusNotFound, notInBucket}, commandRun{stderr: sourceJSON, exit: exitFailure}, []string{sourceWrite}},
		{"paths moved", []string{"relink", "s3://fixture-bucket/demo", "s3://fixture-bucket/edition?revision=2"}, bucket, moved,
			commandRun{stdout: "Relinked sample:demo to sample:edition?revision=2\nRelinked sample:demo/runs to sample:edition?revision=2/runs\n"},
			[]string{bucket + `?path=demo {"to_path":"edition?revision=2"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := lsRedactRoutes(nil, nil)
			routes["GET /api/v1/storage/work"] = []standInAnswer{ok(standInWork)}
			routes["GET /api/v1/storage/archive"] = []standInAnswer{ok(standInArchive)}
			routes["GET /api/v1/storage/sample"] = []standInAnswer{ok(lsRedactBucket)}
			if tc.route != "" {
				routes[tc.route] = []standInAnswer{tc.answer}
			}
			server, stand := serveRoutes(t, routes)

			runAgainst(t, server, tc.args...).check(t, tc.want)
			sameWrites(t, stand, tc.writes...)
		})
	}
}
