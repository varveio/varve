// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// inventory count sends no body and prints what it stored.
func TestInventoryCountPrintsWhatItStored(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	built := `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "manifest_digest": "sha256:9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2", "path_count": 2, "object_count": 20, "total_bytes": 2048, "unsized_files": 0, "coverage": "full", "capped_path_count": 0, "elapsed_seconds": 0.5}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage/archive/figures": {ok(built)},
	})

	runAgainst(t, server, "inventory", "count", "archive").check(t, commandRun{
		stdout: "Counted 20 objects into 2 registered paths of archive from inv_d6jd41gfctc5g3p2m7j0 in 0.5 s\n" +
			"Bytes: 2.0 KiB\n",
	})
	if body := stand.sent[len(stand.sent)-1].body; body != "" {
		t.Errorf("body = %s", body)
	}
}

// A count of one is singular in each line of the receipt.
func TestInventoryCountOnes(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	one := `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "manifest_digest": "sha256:9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2", "path_count": 1, "object_count": 1, "total_bytes": 1, "unsized_files": 0, "coverage": "full", "capped_path_count": 1, "elapsed_seconds": 0.5}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage/archive/figures": {ok(one)},
	})

	runAgainst(t, server, "inventory", "count", "archive").check(t, commandRun{
		stdout: "Counted 1 object into 1 registered path of archive from inv_d6jd41gfctc5g3p2m7j0 in 0.5 s\n" +
			"Bytes: 1 B\n" +
			"Capped lists: 1 path\n",
	})
}

// A path too large to size names the registration and the count that
// size it, but not on a read-only server, which registers nothing.
func TestNotSizedStepOnAReadOnlyServer(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	notSized := refusal(http.StatusUnprocessableEntity, "USAGE_FILE_LIMIT", `{"storage_id": "`+id+`", "path": "big/", "reason": "not_registered", "file_count": 2000000, "exact": true, "limit_files": 1000000}`)
	for _, readOnly := range []bool{false, true} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":          {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
			"GET /api/v1/storage/" + id:            {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
			"GET /api/v1/storage/" + id + "/usage": {notSized},
			"GET /api/v1/record":                   {ok(fmt.Sprintf(`{"server": {"read_only": %t, "features": []}}`, readOnly))},
		})
		got := runAgainst(t, server, "du", "archive:big/")
		step := "  to size it: varve register archive:big/\n  if it is still not sized: varve inventory count archive\n"
		if got.exit != 1 || !strings.Contains(got.stderr, "error: archive:big/ is not sized: it holds more than 1,000,000 objects, and it is not registered\n") || readOnly == strings.Contains(got.stderr, step) {
			t.Errorf("read-only %t: %+v, want the step %q only on a server that writes", readOnly, got, step)
		}
	}
}

// A reason of USAGE_FILE_LIMIT the command does not know is told in the
// server's words, with no step.
func TestUnknownUsageLimitReason(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":          {ok(bucket)},
		"GET /api/v1/storage/" + id:            {ok(bucket)},
		"GET /api/v1/storage/" + id + "/usage": {refusal(http.StatusUnprocessableEntity, "USAGE_FILE_LIMIT", `{"storage_id": "`+id+`", "path": "big/", "reason": "a_later_reason", "file_count": 2000000, "exact": true, "limit_files": 1000000}`)},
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
			"POST /api/v1/storage/archive/figures": {conflict},
			"GET /api/v1/storage/" + id:            {ok(standInArchive)},
			"GET /api/v1/record":                   {ok(fmt.Sprintf(`{"server": {"read_only": %t, "features": []}}`, test.readOnly))},
		})
		want := "error: the server's own words\n"
		if test.step {
			want += "  to count again: varve inventory count archive\n"
		}
		got := runAgainst(t, server, "inventory", "count", "archive")
		if got.exit != 1 || got.stderr != want {
			t.Errorf("%+v: %+v, want stderr %q", test, got, want)
		}
	}
}
