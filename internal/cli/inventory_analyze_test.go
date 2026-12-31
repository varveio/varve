// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// analysisEnded is the answer of getInventory once the analysis of the inventory
// in use of archive has ended as answer: completed with its body as the result,
// or failed with its error.
func analysisEnded(answer standInAnswer) standInAnswer {
	status, result, failure := "completed", answer.body, "null"
	if answer.status != http.StatusOK {
		status, result = "failed", "null"
		failure = strings.TrimSuffix(strings.TrimPrefix(answer.body, `{"error": `), "}")
	}
	return ok(analyzedInventory(`{"id": "ana_d6jgb1gfctc5g3p2m7l0", "status": "` + status + `", "started_at": "2026-11-26T09:18:40Z", "progress": null, "result": ` + result + `, "error": ` + failure + `}`))
}

// analyzedInventory is the inventory in use of archive with the member analysis.
func analyzedInventory(analysis string) string {
	return `{"id": "inv_d6jd41gfctc5g3p2m7j0", "storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "origin": "server", "files_kept": "in_record", "refreshable": true, "status": "completed", "in_use": true, "progress": null, "result": null, "error": null, "use_error": null, "analysis": ` + analysis + `}`
}

// jsonError is what -o json writes on standard error for a failure with no
// details.
func jsonError(code, message string) string {
	return "{\n  \"error\": {\n    \"code\": \"" + code + "\",\n    \"details\": {},\n    \"message\": \"" + message + "\",\n    \"request_id\": null\n  }\n}\n"
}

const runningAnalysis = `{"id": "ana_d6jgb1gfctc5g3p2m7l0", "status": "running", "started_at": "2026-11-26T09:18:40Z", "progress": null, "result": null, "error": null}`

// TestInventoryAnalyze checks the rules inventory analyze sends and what
// it prints of the analysis, which has ended when it is asked for again: only what it kept when it changed nothing,
// the folders it registered and unregistered, the first ten of more, and a
// count of one in the singular; past the limit of automatic
// registrations, the steps of a larger N or a larger limit; after a
// conflict, the step to analyze again, but on a read-only server, and for
// a reason the command does not know.
func TestInventoryAnalyze(t *testing.T) {
	const route = "POST /api/v1/storage/archive/inventories/analyze"
	built := `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "manifest_digest": "sha256:9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2", "path_count": 16, "automatic_path_count": 14, "file_count": 2000, "size_bytes": 2048, "unsized_files": 0, "coverage": "full", "capped_path_count": 0, "elapsed_seconds": 1.5,
		"patterns": {"whole_sample_path_count": 7, "full_read_path_count": 1, "estimated_path_count": 1, "sample_limit": 4096, "pattern_counts": "fresh"}, "read_count": 2,
		"automatic": {"register_min_objects": 1000, "register_parents": true, "registered_count": 12, "registered_paths": ["a/", "b/", "c/", "d/", "e/", "f/", "g/", "h/", "i/", "j/", "k/", "l/"], "removed_count": 1, "removed_paths": ["old/"], "kept_count": 2, "invalid_name_count": 0, "truncated": false}}`
	plain := strings.Replace(built, built[strings.Index(built, `"automatic": {`):strings.Index(built, ` "truncated"`)], `"automatic": {"register_min_objects": null, "register_parents": true, "registered_count": 0, "registered_paths": [], "removed_count": 0, "removed_paths": [], "kept_count": 1, "invalid_name_count": 0,`, 1)
	plain = strings.Replace(plain, `"pattern_counts": "fresh"}, "read_count": 2`, `"pattern_counts": "sampled"}, "read_count": 1`, 1)
	plain = strings.Replace(plain, `"automatic_path_count": 14`, `"automatic_path_count": 1`, 1)
	quiet := `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "manifest_digest": "sha256:9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2", "path_count": 2, "automatic_path_count": 0, "file_count": 20, "size_bytes": 2048, "unsized_files": 0, "coverage": "full", "capped_path_count": 0, "elapsed_seconds": 0.5, "read_count": 1,
		"patterns": {"whole_sample_path_count": 2, "full_read_path_count": 0, "estimated_path_count": 0, "no_known_patterns_path_count": 0, "sample_limit": 4096, "pattern_counts": "sampled"},
		"automatic": {"register_min_objects": null, "register_parents": true, "registered_count": 0, "registered_paths": [], "removed_count": 0, "removed_paths": [], "kept_count": 0, "invalid_name_count": 0, "truncated": false}}`
	one := `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "manifest_digest": "sha256:9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2", "path_count": 2, "automatic_path_count": 1, "file_count": 1, "size_bytes": 1, "unsized_files": 0, "coverage": "full", "capped_path_count": 1, "elapsed_seconds": 0.5, "read_count": 1,
		"patterns": {"whole_sample_path_count": 2, "full_read_path_count": 0, "estimated_path_count": 0, "no_known_patterns_path_count": 0, "sample_limit": 4096, "pattern_counts": "sampled"},
		"automatic": {"register_min_objects": 1, "register_parents": false, "registered_count": 1, "registered_paths": ["lab/"], "removed_count": 0, "removed_paths": [], "kept_count": 0, "invalid_name_count": 0, "truncated": false}}`
	eleven := strings.Replace(one, `"removed_count": 0, "removed_paths": []`, `"removed_count": 1200, "removed_paths": ["a/", "b/", "c/", "d/", "e/", "f/", "g/", "h/", "i/", "j/", "k/"]`, 1)
	conflict := func(reason string) standInAnswer {
		return refusal(http.StatusConflict, "INVENTORY_CONFLICT", `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "expected_inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "reason": "`+reason+`"}`)
	}
	const analyzeAgain = "  to analyze again: varve inventory analyze archive\n"

	for _, test := range []struct {
		name     string
		args     []string
		answer   standInAnswer
		readOnly bool
		// body is what analyzeInventory is sent; "" when nothing is sent.
		body string
		want commandRun
	}{
		{
			name:   "rules given",
			args:   []string{"--register-min-objects", "1000", "--register-parents", "--pattern-counts", "fresh"},
			answer: ok(built),
			body:   `{"pattern_counts":"fresh","register_min_objects":1000,"register_parents":true}`,
			want: commandRun{stdout: "Analyzed 2,000 objects into 2 registered paths and 14 automatic registrations of archive from inv_d6jd41gfctc5g3p2m7j0 in 1.5 s\n" +
				"Bytes: 2.0 KiB\n" +
				"Patterns: 7 paths from a whole sample, 1 from a full read, 1 estimated from samples of up to 4,096 names plus the largest files; the inventory was read twice\n" +
				"Folders of at least 1,000 objects or above registered paths: 12 registered, 1 unregistered, 2 kept\n" +
				"  registered    a/\n  registered    b/\n  registered    c/\n  registered    d/\n  registered    e/\n" +
				"  registered    f/\n  registered    g/\n  registered    h/\n  registered    i/\n  registered    j/\n" +
				"  registered    and 2 more\n" +
				"  unregistered  old/\n",
				stderr: "note: the folders above are the first 10 registered\n  to list every automatic registration: varve find archive: --query automatic:true\n"},
		},
		{
			name:   "no rule given: only what it kept",
			answer: ok(plain),
			body:   `{}`,
			want: commandRun{stdout: "Analyzed 2,000 objects into 15 registered paths and 1 automatic registration of archive from inv_d6jd41gfctc5g3p2m7j0 in 1.5 s\n" +
				"Bytes: 2.0 KiB\n" +
				"Patterns: 7 paths from a whole sample, 1 from a full read, 1 estimated from samples of up to 4,096 names plus the largest files\n" +
				"Folders above registered paths: 1 kept\n"},
		},
		{
			name:   "--no-register-min-objects sends null; no folder found, kept or left out prints no line of them",
			args:   []string{"--no-register-min-objects"},
			answer: ok(quiet),
			body:   `{"register_min_objects":null}`,
			want: commandRun{stdout: "Analyzed 20 objects into 2 registered paths of archive from inv_d6jd41gfctc5g3p2m7j0 in 0.5 s\n" +
				"Bytes: 2.0 KiB\n" +
				"Patterns: 2 paths from a whole sample, 0 from a full read, 0 estimated from samples of up to 4,096 names plus the largest files\n"},
		},
		{
			name:   "counts of one",
			args:   []string{"--register-min-objects", "1", "--no-register-parents"},
			answer: ok(one),
			body:   `{"register_min_objects":1,"register_parents":false}`,
			want: commandRun{stdout: "Analyzed 1 object into 1 registered path and 1 automatic registration of archive from inv_d6jd41gfctc5g3p2m7j0 in 0.5 s\n" +
				"Bytes: 1 B\n" +
				"Extension lists cut short: 1 path\n" +
				"Patterns: 2 paths from a whole sample, 0 from a full read, 0 estimated from samples of up to 4,096 names plus the largest files\n" +
				"Folders of at least 1 object: 1 registered, 0 unregistered, 0 kept\n" +
				"  registered    lab/\n"},
		},
		{
			name:   "more than ten unregistered",
			args:   []string{"--register-min-objects", "1", "--no-register-parents"},
			answer: ok(eleven),
			body:   `{"register_min_objects":1,"register_parents":false}`,
			want: commandRun{stdout: "Analyzed 1 object into 1 registered path and 1 automatic registration of archive from inv_d6jd41gfctc5g3p2m7j0 in 0.5 s\n" +
				"Bytes: 1 B\n" +
				"Extension lists cut short: 1 path\n" +
				"Patterns: 2 paths from a whole sample, 0 from a full read, 0 estimated from samples of up to 4,096 names plus the largest files\n" +
				"Folders of at least 1 object: 1 registered, 1,200 unregistered, 0 kept\n" +
				"  registered    lab/\n" +
				"  unregistered  a/\n  unregistered  b/\n  unregistered  c/\n  unregistered  d/\n  unregistered  e/\n" +
				"  unregistered  f/\n  unregistered  g/\n  unregistered  h/\n  unregistered  i/\n  unregistered  j/\n" +
				"  unregistered  and 1,190 more\n",
				stderr: "note: the folders above are the first 10 unregistered\n  to have the next analysis name up to 1,000: add -o json\n"},
		},
		{
			name:   "past the limit: the limit it needs, or a larger N",
			args:   []string{"--register-min-objects", "1000", "--register-limit", "2"},
			answer: refusal(http.StatusUnprocessableEntity, "REGISTRATION_LIMIT", `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "register_min_objects": 1000, "register_parents": true, "register_limit": 2, "automatic_path_count": 51}`),
			body:   `{"register_limit":2,"register_min_objects":1000}`,
			want: commandRun{
				stderr: "error: the server's own words\n  to allow that many: varve inventory analyze archive --register-min-objects 1000 --register-limit 51\n  to register fewer folders: give --register-min-objects more than 1000\n",
				exit:   1,
			},
		},
		{
			name:   "past the limit with the rule by object count off: the limit it needs",
			args:   []string{"--no-register-min-objects", "--pattern-counts", "fresh"},
			answer: refusal(http.StatusUnprocessableEntity, "REGISTRATION_LIMIT", `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "register_min_objects": null, "register_parents": true, "register_limit": 10000, "automatic_path_count": 10001}`),
			body:   `{"pattern_counts":"fresh","register_min_objects":null}`,
			want: commandRun{
				stderr: "error: the server's own words\n  to allow that many: varve inventory analyze archive --no-register-min-objects --register-limit 10001 --pattern-counts fresh\n",
				exit:   1,
			},
		},
		{name: "a conflict of registrations", answer: conflict("registrations"), body: `{}`, want: commandRun{stderr: "error: the server's own words\n" + analyzeAgain, exit: 1}},
		{name: "a conflict of the inventory", answer: conflict("inventory"), body: `{}`, want: commandRun{stderr: "error: the server's own words\n" + analyzeAgain, exit: 1}},
		{name: "a conflict on a read-only server", answer: conflict("registrations"), readOnly: true, body: `{}`, want: commandRun{stderr: "error: the server's own words\n", exit: 1}},
		{name: "a conflict for a reason not known", answer: conflict("a_later_reason"), body: `{}`, want: commandRun{stderr: "error: the server's own words\n", exit: 1}},
		{name: "--register-limit with --no-register-parents alone", args: []string{"--no-register-parents", "--no-register-min-objects", "--register-limit", "2"}, want: commandRun{stderr: "error: --register-limit needs a rule, and --no-register-min-objects and --no-register-parents turn both off\n  see: varve inventory analyze --help\n", exit: 2}},
		{name: "both parents flags", args: []string{"--register-parents", "--no-register-parents"}, want: commandRun{stderr: "error: --register-parents and --no-register-parents cannot be used together\n  see: varve inventory analyze --help\n", exit: 2}},
		{name: "both min-objects flags", args: []string{"--register-min-objects", "5", "--no-register-min-objects"}, want: commandRun{stderr: "error: --register-min-objects and --no-register-min-objects cannot be used together\n  see: varve inventory analyze --help\n", exit: 2}},
		{name: "--register-min-objects 0", args: []string{"--register-min-objects", "0"}, want: commandRun{stderr: "error: --register-min-objects must be at least 1; --no-register-min-objects registers no folder by its count of objects\n  see: varve inventory analyze --help\n", exit: 2}},
		{name: "--register-limit 0", args: []string{"--register-limit", "0"}, want: commandRun{stderr: "error: --register-limit must be at least 1\n  see: varve inventory analyze --help\n", exit: 2}},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				route: {ok(changedInventory(analyzedInventory(runningAnalysis), true))},
				"GET /api/v1/inventories/inv_d6jd41gfctc5g3p2m7j0": {analysisEnded(test.answer)},
				"GET /api/v1/storage/archive":                      {ok(standInArchive)},
				"GET /api/v1/storage/" + "bk_d6jc2u0fctc5g3p2m7hg": {ok(standInArchive)},
				"GET /api/v1/record":                               {ok(fmt.Sprintf(`{"server": {"read_only": %t, "features": []}}`, test.readOnly))},
			})

			runAgainst(t, server, append([]string{"inventory", "analyze", "archive"}, test.args...)...).check(t, test.want)
			var want []string
			if test.body != "" {
				want = append(want, route+" "+test.body)
			}
			sameWrites(t, stand, want...)
		})
	}
}

// TestInventoryAnalyzeWaits checks how inventory analyze ends when the analysis
// it waited for ends in each way that prints no totals, when the server does not
// know it any more or shows another in its place, and when another one is on its
// way. With -o json it prints the result alone, as the server answered it. It asks
// for the analysis that analyzeInventory answered, by its ID.
func TestInventoryAnalyzeWaits(t *testing.T) {
	const (
		route     = "POST /api/v1/storage/archive/inventories/analyze"
		inventory = "GET /api/v1/inventories/inv_d6jd41gfctc5g3p2m7j0"
		again     = "\n  to analyze it again: varve inventory analyze archive\n"
	)
	started := ok(changedInventory(analyzedInventory(runningAnalysis), true))
	ended := func(status string) []standInAnswer {
		return []standInAnswer{ok(analyzedInventory(runningAnalysis)), ok(analyzedInventory(strings.Replace(runningAnalysis, "running", status, 1)))}
	}
	other := analysisEnded(ok(`{"file_count": 7}`))
	other.body = strings.Replace(other.body, "ana_d6jgb1gfctc5g3p2m7l0", "ana_d6jgb30fctc5g3p2m7lg", 1)
	for _, test := range []struct {
		name   string
		args   []string
		start  standInAnswer
		polled []standInAnswer
		want   commandRun
	}{
		{"canceled", nil, started, ended("canceled"), commandRun{stderr: "error: the analysis of archive was canceled, and nothing was stored" + again, exit: 1}},
		{"interrupted", nil, started, ended("interrupted"), commandRun{stderr: "error: the server stopped before the analysis of archive ended, and nothing was stored" + again, exit: 1}},
		{
			"not known after a restart", nil, started, []standInAnswer{ok(analyzedInventory(runningAnalysis)), ok(analyzedInventory("null"))},
			commandRun{stderr: "error: the server no longer knows how the analysis of archive ended, as after a restart" + again, exit: 1},
		},
		{
			"another in its place", []string{"-o", "json"}, started, []standInAnswer{ok(analyzedInventory(runningAnalysis)), other},
			commandRun{stderr: jsonError("UNAVAILABLE", "another analysis of archive has started since, and the server no longer knows how this one ended"), exit: 1},
		},
		{
			"canceled, -o json", []string{"-o", "json"}, started, ended("canceled"),
			commandRun{stderr: jsonError("CANCELED", "the analysis of archive was canceled, and nothing was stored"), exit: 1},
		},
		{
			"another on its way", nil,
			refusal(http.StatusConflict, "INVENTORY_IN_PROGRESS", `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0"}`), nil,
			commandRun{stderr: "error: archive already has another analysis in progress (of inv_d6jd41gfctc5g3p2m7j0)\n  to stop that analysis: varve inventory cancel inv_d6jd41gfctc5g3p2m7j0\n", exit: 1},
		},
		{
			"-o json", []string{"-o", "json"}, started, []standInAnswer{ok(analyzedInventory(runningAnalysis)), analysisEnded(ok(`{"file_count": 7, "a_later_member": 1}`))},
			commandRun{stdout: "{\n  \"file_count\": 7,\n  \"a_later_member\": 1\n}\n"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				route:                         {test.start},
				inventory:                     test.polled,
				"GET /api/v1/storage/archive": {ok(standInArchive)},
				"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg": {ok(standInArchive)},
			})
			runAgainst(t, server, append([]string{"inventory", "analyze", "archive"}, test.args...)...).check(t, test.want)
			if asked, want := stand.queries(inventory), slices.Repeat([]string{"analysis=ana_d6jgb1gfctc5g3p2m7l0"}, len(test.polled)); !slices.Equal(asked, want) {
				t.Errorf("the inventory was asked for with %q, want %q", asked, want)
			}
		})
	}
}

// TestStepToAnalyze checks the step du gives to store the totals of a
// path too large to read whole, with the connection flags given: the
// analysis, which registers every folder that large, where the inventory
// lists the whole Bucket and the server writes; registering the path
// under a truncated inventory, which an analysis registers no folder of
// by its objects; none on a read-only server, which counts nothing, or
// for a reason of USAGE_READ_LIMIT the command does not know.
func TestStepToAnalyze(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	readLimit := func(reason string) standInAnswer {
		return refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"storage_id": "`+id+`", "path": "big/", "reason": "`+reason+`", "file_count": 2000000, "file_count_exact": true, "limit_files": 1000000}`)
	}
	countedWhole := func(coverage string) standInAnswer {
		return ok(`{"storage_id": "` + id + `", "path": "big/", "kind": "prefix", "inventory_id": "` + standInInventoryID + `", "observed_at": "2026-11-27T17:17:00Z", "coverage": "` + coverage + `", "totals_only": true, ` +
			`"subtree": {"file_count": 2000000, "size_bytes": 2048}, "direct": {"file_count": null, "size_bytes": null}, "children": [], "classes": [], "registered": []}`)
	}
	const notSized = "error: archive:big/ has no stored totals: it holds more than 1,000,000 objects, and it is not registered\n"
	const counted = "note: archive:big/ is counted whole, from the stored totals of the registered path above it: its folders and the files directly in it are not listed\n"

	for _, test := range []struct {
		name     string
		usage    standInAnswer
		readOnly bool
		want     commandRun
	}{
		{
			name:  "not sized",
			usage: readLimit("not_registered"),
			want:  commandRun{stderr: notSized + "  to store its totals: varve inventory analyze archive\n  if it still has none: varve register archive:big/\n", exit: 1},
		},
		{name: "not sized, on a read-only server", usage: readLimit("not_registered"), readOnly: true, want: commandRun{stderr: notSized, exit: 1}},
		{name: "a reason not known", usage: readLimit("a_later_reason"), want: commandRun{stderr: "error: the server's own words\n", exit: 1}},
		{
			name:  "counted whole, of a full inventory",
			usage: countedWhole("full"),
			want: commandRun{
				stdout: "Inventory as of 2026-11-27 17:17 UTC · Nd ago\nPATH              FILES     SIZE\narchive:big/  2,000,000  2.0 KiB\n",
				stderr: counted + "  to list them: varve inventory analyze archive\n",
			},
		},
		{
			name:  "counted whole, of a truncated inventory",
			usage: countedWhole("truncated"),
			want: commandRun{
				stdout: "Inventory as of 2026-11-27 17:17 UTC · Nd ago\nPATH               FILES      SIZE\narchive:big/  ≥2,000,000  ≥2.0 KiB\n",
				stderr: counted + "  to list them: varve register archive:big/\nwarning: the listing is not complete\n",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive":          {ok(bucket)},
				"GET /api/v1/storage/" + id:            {ok(bucket)},
				"GET /api/v1/storage/" + id + "/usage": {test.usage},
				"GET /api/v1/record":                   {ok(fmt.Sprintf(`{"server": {"read_only": %t, "features": []}}`, test.readOnly))},
				"POST /api/v1/paths/query":             {ok(`{"items": [], "next_cursor": null}`)},
			})

			got := runAgainst(t, server, "du", "archive:big/")
			got.stdout = inventoryAge.ReplaceAllString(got.stdout, "Nd ago")
			got.check(t, test.want)
		})
	}
}
