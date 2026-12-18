// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// A request the stored totals of a large path do not answer is told to
// read what they hold, `varve du TARGET`, which answers it, and never to
// register a folder and count, which answers no filter or deeper tree.
// Where the refused request was that plain du already, the step is the
// count that replaces the figures, and none on a read-only server.
func TestNeedsFilesStepsLeadToAnAnswer(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	needsFiles := refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"storage_id": "`+id+`", "path": "big/", "reason": "detail_not_stored", "file_count": 200000000, "file_count_exact": true, "limit_files": 100000000}`)
	sentence := "error: archive:big/ holds more than 100,000,000 files, and its stored totals do not answer this: a filter, a deeper tree, the largest items and some orders need each file\n"
	for _, readOnly := range []bool{false, true} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":          {ok(bucket)},
			"GET /api/v1/storage/" + id:            {ok(bucket)},
			"GET /api/v1/storage/" + id + "/usage": {needsFiles},
			"GET /api/v1/record":                   {ok(fmt.Sprintf(`{"server": {"read_only": %t, "features": []}}`, readOnly))},
		})
		for _, args := range [][]string{{"-d", "2"}, {"-q", "ext:bam"}, {"-t", "area=work"}, {"--sort", "name"}} {
			runAgainst(t, server, append([]string{"du", "archive:big/"}, args...)...).check(t, commandRun{
				stderr: sentence + "  to see what its stored totals hold: varve du archive:big/\n",
				exit:   1,
			})
		}
		want := sentence
		if !readOnly {
			want += "  to store them again: varve inventory analyze archive\n"
		}
		runAgainst(t, server, "du", "archive:big/", "-o", "tsv").check(t, commandRun{stderr: want, exit: 1})
	}
}

// A large path while an imported listing of one prefix is in use, which no
// count reads: du says it in the server's words with no step, and show
// leaves its Cost line out with the warning, never advising a count.
func TestPrefixListingRefusalAdvisesNoCount(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	limited := refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"storage_id": "`+id+`", "path": "big/", "reason": "prefix_listing", "file_count": 200000000, "file_count_exact": true, "limit_files": 100000000}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":          {ok(bucket)},
		"GET /api/v1/storage/" + id:            {ok(bucket)},
		"GET /api/v1/storage/" + id + "/usage": {limited},
		"GET /api/v1/storage/" + id + "/path":  {ok(`{"storage_id": "` + id + `", "path": "big/", "registered_at": "2026-11-01T00:00:00Z", "updated_at": "2026-11-01T00:00:00Z", "registration_method": "manual", "tags": {}, "effective_tags": {}, "attributes": {}, "description": null, "observation": null}`)},
		"GET /api/v1/record":                   {ok(`{"server": {"read_only": false, "features": []}}`)},
	})
	runAgainst(t, server, "du", "archive:big/").check(t, commandRun{stderr: "error: the server's own words\n", exit: 1})
	shown := runAgainst(t, server, "show", "archive:big/")
	if strings.Contains(shown.stdout, "Cost") || !strings.Contains(shown.stderr, "the cost of archive:big/ could not be read: the server's own words") || strings.Contains(shown.stderr, "inventory analyze") {
		t.Errorf("show = %+v", shown)
	}
}
