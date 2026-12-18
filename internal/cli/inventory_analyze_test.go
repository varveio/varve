// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// inventory analyze sends the rules it is given and prints what they did,
// only what it kept when it changed nothing; past the limit of
// --register-min-objects it names a larger N; and --register-limit with
// --no-register-parents alone is a mistake, as are both parents flags.
func TestInventoryCountRegistersAutomatically(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	built := `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "manifest_digest": "sha256:9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2", "path_count": 9, "automatic_path_count": 7, "object_count": 2000, "total_bytes": 2048, "unsized_files": 0, "coverage": "full", "capped_path_count": 0, "elapsed_seconds": 1.5,
		"patterns": {"whole_sample_path_count": 7, "full_read_path_count": 1, "estimated_path_count": 1, "sample_limit": 4096, "pattern_counts": "fresh"}, "read_count": 2,
		"automatic": {"register_min_objects": 1000, "register_parents": true, "registered_count": 7, "removed_count": 1, "kept_count": 2, "invalid_name_count": 0, "truncated": false}}`
	plain := strings.Replace(built, `"automatic": {"register_min_objects": 1000, "register_parents": true, "registered_count": 7, "removed_count": 1, "kept_count": 2, "invalid_name_count": 0,`, `"automatic": {"register_min_objects": null, "register_parents": true, "registered_count": 0, "removed_count": 0, "kept_count": 1, "invalid_name_count": 0,`, 1)
	plain = strings.Replace(plain, `"pattern_counts": "fresh"}, "read_count": 2`, `"pattern_counts": "sampled"}, "read_count": 1`, 1)
	plain = strings.Replace(plain, `"automatic_path_count": 7`, `"automatic_path_count": 1`, 1)
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage/archive/analysis": {ok(built), refusal(http.StatusUnprocessableEntity, "REGISTRATION_LIMIT", `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "register_min_objects": 1000, "register_parents": true, "register_limit": 2, "automatic_path_count": 3}`), ok(plain)},
	})

	runAgainst(t, server, "inventory", "analyze", "archive", "--register-min-objects", "1000", "--register-parents", "--pattern-counts", "fresh").check(t, commandRun{
		stdout: "Analyzed 2,000 objects into 2 registered paths and 7 automatic registrations of archive from inv_d6jd41gfctc5g3p2m7j0 in 1.5 s\n" +
			"Bytes: 2.0 KiB\n" +
			"Patterns: 7 paths from a whole sample, 1 from a full read, 1 estimated from samples of up to 4,096 names plus the largest files; the inventory was read twice\n" +
			"Folders of at least 1,000 objects or above registered paths: 7 registered, 1 unregistered, 2 kept\n",
	})
	if body := stand.sent[len(stand.sent)-1].body; body != `{"pattern_counts":"fresh","register_min_objects":1000,"register_parents":true}` {
		t.Errorf("body = %s", body)
	}

	runAgainst(t, server, "inventory", "analyze", "archive", "--register-min-objects", "1000", "--register-limit", "2").check(t, commandRun{
		stderr: "error: the server's own words\n  to register fewer folders: varve inventory analyze archive --register-min-objects 2000\n  to allow more automatic registrations: varve inventory analyze archive --register-min-objects 1000 --register-limit 4\n",
		exit:   1,
	})

	runAgainst(t, server, "inventory", "analyze", "archive").check(t, commandRun{
		stdout: "Analyzed 2,000 objects into 8 registered paths and 1 automatic registration of archive from inv_d6jd41gfctc5g3p2m7j0 in 1.5 s\n" +
			"Bytes: 2.0 KiB\n" +
			"Patterns: 7 paths from a whole sample, 1 from a full read, 1 estimated from samples of up to 4,096 names plus the largest files\n" +
			"Folders above registered paths: 1 kept\n",
	})
	if body := stand.sent[len(stand.sent)-1].body; body != `{}` {
		t.Errorf("plain body = %s", body)
	}

	for _, args := range [][]string{{"--no-register-parents", "--no-register-min-objects", "--register-limit", "2"}, {"--register-parents", "--no-register-parents"}, {"--register-min-objects", "5", "--no-register-min-objects"}} {
		if run := runAgainst(t, server, append([]string{"inventory", "analyze", "archive"}, args...)...); run.exit != 2 {
			t.Errorf("%v: exit %d, %q", args, run.exit, run.stderr)
		}
	}
}

// --no-register-min-objects sends the rule as null; a count that found,
// kept and left out no folder prints no line of them; and a refusal at
// the limit with the rule by object count off gives the step of a larger
// limit alone.
func TestInventoryCountWithoutTheRuleByObjectCount(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	quiet := `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "manifest_digest": "sha256:9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2", "path_count": 2, "automatic_path_count": 0, "object_count": 20, "total_bytes": 2048, "unsized_files": 0, "coverage": "full", "capped_path_count": 0, "elapsed_seconds": 0.5, "read_count": 1,
		"patterns": {"whole_sample_path_count": 2, "full_read_path_count": 0, "estimated_path_count": 0, "no_known_patterns_path_count": 0, "sample_limit": 4096, "pattern_counts": "sampled"},
		"automatic": {"register_min_objects": null, "register_parents": true, "registered_count": 0, "removed_count": 0, "kept_count": 0, "invalid_name_count": 0, "truncated": false}}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage/archive/analysis": {ok(quiet), refusal(http.StatusUnprocessableEntity, "REGISTRATION_LIMIT", `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "register_min_objects": null, "register_parents": true, "register_limit": 10000, "automatic_path_count": 10001}`)},
	})

	runAgainst(t, server, "inventory", "analyze", "archive", "--no-register-min-objects").check(t, commandRun{
		stdout: "Analyzed 20 objects into 2 registered paths of archive from inv_d6jd41gfctc5g3p2m7j0 in 0.5 s\n" +
			"Bytes: 2.0 KiB\n" +
			"Patterns: 2 paths from a whole sample, 0 from a full read, 0 estimated from samples of up to 4,096 names plus the largest files\n",
	})
	if body := stand.sent[len(stand.sent)-1].body; body != `{"register_min_objects":null}` {
		t.Errorf("body = %s", body)
	}

	runAgainst(t, server, "inventory", "analyze", "archive", "--no-register-min-objects", "--pattern-counts", "fresh").check(t, commandRun{
		stderr: "error: the server's own words\n  to allow more automatic registrations: varve inventory analyze archive --no-register-min-objects --register-limit 20000 --pattern-counts fresh\n",
		exit:   1,
	})
}

// A count of one is singular in each line of the receipt, and a number
// below 1 for either limit is a command-line mistake that sends nothing.
func TestInventoryCountOnes(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	one := `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "manifest_digest": "sha256:9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2", "path_count": 2, "automatic_path_count": 1, "object_count": 1, "total_bytes": 1, "unsized_files": 0, "coverage": "full", "capped_path_count": 1, "elapsed_seconds": 0.5, "read_count": 1,
		"patterns": {"whole_sample_path_count": 2, "full_read_path_count": 0, "estimated_path_count": 0, "no_known_patterns_path_count": 0, "sample_limit": 4096, "pattern_counts": "sampled"},
		"automatic": {"register_min_objects": 1, "register_parents": false, "registered_count": 1, "removed_count": 0, "kept_count": 0, "invalid_name_count": 0, "truncated": false}}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage/archive/analysis": {ok(one)},
	})

	runAgainst(t, server, "inventory", "analyze", "archive", "--register-min-objects", "1", "--no-register-parents").check(t, commandRun{
		stdout: "Analyzed 1 object into 1 registered path and 1 automatic registration of archive from inv_d6jd41gfctc5g3p2m7j0 in 0.5 s\n" +
			"Bytes: 1 B\n" +
			"Extension lists cut short: 1 path\n" +
			"Patterns: 2 paths from a whole sample, 0 from a full read, 0 estimated from samples of up to 4,096 names plus the largest files\n" +
			"Folders of at least 1 object: 1 registered, 0 unregistered, 0 kept\n",
	})
	sent := len(stand.sent)
	for _, args := range [][]string{{"--register-min-objects", "0"}, {"--register-limit", "0"}} {
		if got := runAgainst(t, server, append([]string{"inventory", "analyze", "archive"}, args...)...); got.exit != 2 || !strings.Contains(got.stderr, "must be at least 1") {
			t.Errorf("%v = %+v, want a command-line mistake", args, got)
		}
	}
	if len(stand.sent) != sent {
		t.Errorf("a mistake sent %d requests", len(stand.sent)-sent)
	}
}

// A path too large to read whole names the analysis that stores its totals, with the
// connection flags given, but not on a read-only server, which counts
// nothing.
func TestNotSizedStepOnAReadOnlyServer(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	notSized := refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"storage_id": "`+id+`", "path": "big/", "reason": "not_registered", "file_count": 2000000, "file_count_exact": true, "limit_files": 1000000}`)
	for _, readOnly := range []bool{false, true} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":          {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
			"GET /api/v1/storage/" + id:            {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
			"GET /api/v1/storage/" + id + "/usage": {notSized},
			"GET /api/v1/record":                   {ok(fmt.Sprintf(`{"server": {"read_only": %t, "features": []}}`, readOnly))},
		})
		got := runAgainst(t, server, "du", "archive:big/")
		step := "  to store its totals: varve inventory analyze archive\n  if it still has none: varve register archive:big/\n"
		if got.exit != 1 || !strings.Contains(got.stderr, "error: archive:big/ has no stored totals: it holds more than 1,000,000 objects, and it is not registered\n") || readOnly == strings.Contains(got.stderr, step) {
			t.Errorf("read-only %t: %+v, want the step %q only on a server that writes", readOnly, got, step)
		}
	}
}

// A reason of USAGE_READ_LIMIT the command does not know is told in the
// server's words, with no step.
func TestUnknownUsageLimitReason(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":          {ok(bucket)},
		"GET /api/v1/storage/" + id:            {ok(bucket)},
		"GET /api/v1/storage/" + id + "/usage": {refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"storage_id": "`+id+`", "path": "big/", "reason": "a_later_reason", "file_count": 2000000, "file_count_exact": true, "limit_files": 1000000}`)},
		"GET /api/v1/record":                   {ok(`{"server": {"read_only": false, "features": []}}`)},
	})
	runAgainst(t, server, "du", "archive:big/").check(t, commandRun{stderr: "error: the server's own words\n", exit: 1})
}

// A count refused because a path was registered or unregistered, or the
// inventory in use changed, as it read stored nothing: the error gives
// the count again as its step, but on a read-only server, and a reason
// the command does not know none.
func TestInventoryCountConflictStep(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	for _, test := range []struct {
		reason   string
		readOnly bool
		step     bool
	}{
		{"registrations", false, true},
		{"inventory", false, true},
		{"registrations", true, false},
		{"a_later_reason", false, false},
	} {
		conflict := refusal(http.StatusConflict, "INVENTORY_CONFLICT", `{"storage_id": "`+id+`", "expected_inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "reason": "`+test.reason+`"}`)
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/storage/archive/analysis": {conflict},
			"GET /api/v1/storage/" + id:             {ok(standInArchive)},
			"GET /api/v1/record":                    {ok(fmt.Sprintf(`{"server": {"read_only": %t, "features": []}}`, test.readOnly))},
		})
		want := "error: the server's own words\n"
		if test.step {
			want += "  to analyze again: varve inventory analyze archive\n"
		}
		got := runAgainst(t, server, "inventory", "analyze", "archive")
		if got.exit != 1 || got.stderr != want {
			t.Errorf("%+v: %+v, want stderr %q", test, got, want)
		}
	}
}

// A path counted whole from the stored totals above it is listed by the
// count, which registers every folder that large, where the inventory
// lists the whole Bucket; under a truncated inventory, which a count
// registers no folder of by its objects, by registering the path.
func TestCountedWholeStep(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	for coverage, step := range map[string]string{
		"full":      "  to list them: varve inventory analyze archive\n",
		"truncated": "  to list them: varve register archive:big/\n",
	} {
		whole := `{"storage_id": "` + id + `", "path": "big/", "kind": "prefix", "inventory_id": "` + standInInventoryID + `", "observed_at": "2026-11-27T17:17:00Z", "coverage": "` + coverage + `", "totals_only": true, ` +
			`"subtree": {"file_count": 2000000, "size_bytes": 2048}, "direct": {"file_count": null, "size_bytes": null}, "children": [], "classes": [], "registered": []}`
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":          {ok(bucket)},
			"GET /api/v1/storage/" + id:            {ok(bucket)},
			"GET /api/v1/storage/" + id + "/usage": {ok(whole)},
			"GET /api/v1/record":                   {ok(`{"server": {"read_only": false, "features": []}}`)},
			"POST /api/v1/paths/query":             {ok(`{"items": [], "next_cursor": null}`)},
		})
		got := runAgainst(t, server, "du", "archive:big/")
		if got.exit != 0 || !strings.Contains(got.stderr, "archive:big/ is counted whole, from the stored totals of the registered path above it") || !strings.Contains(got.stderr, step) {
			t.Errorf("coverage %s: %+v, want the step %q", coverage, got, step)
		}
	}
}
