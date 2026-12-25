// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

// osc8 opens a terminal hyperlink and starts a line, as a hostile server
// could send it in any text of an answer.
const osc8 = `\u001b]8;;http://x\u0007\n`

// osc8Shown is osc8 as a text view writes it.
const osc8Shown = `\u{1B}]8;;http://x\u{7}\u{A}`

// hostileAnswers are the answers of a server that puts osc8 in each text
// a detail view prints, by request path.
var hostileAnswers = map[string]string{
	"/api/v1/storage/" + bucketID: `{
  "id": "` + bucketID + osc8 + `",
  "slug": "archive",
  "kind": "bucket",
  "reader": "client` + osc8 + `",
  "protocol": "s3` + osc8 + `",
  "uri": "s3://archive` + osc8 + `",
  "description": "d` + osc8 + `",
  "tags": {
    "team": "t` + osc8 + `"
  },
  "inventory_id": "` + inventoryID + osc8 + `",
  "live_listing": false,
  "anonymous": false,
  "cloud_account_id": null,
  "settings": {},
  "created_at": "2026-11-28T10:00:00Z",
  "updated_at": "2026-11-28T10:00:00Z"
}`,
	"/api/v1/machines/" + machineID: `{
  "id": "` + machineID + osc8 + `",
  "slug": "lab",
  "description": "d` + osc8 + `",
  "tags": {
    "team": "t` + osc8 + `"
  },
  "filesystem_count": 0,
  "created_at": "2026-11-28T10:00:00Z",
  "updated_at": "2026-11-28T10:00:00Z"
}`,
	"/api/v1/storage/" + bucketID + "\x1b]8;;http://x\a\n/path": `{
  "storage_id": "` + bucketID + `",
  "path": "key",
  "description": "d` + osc8 + `",
  "tags": {
    "team": "t` + osc8 + `"
  },
  "effective_tags": {
    "team": {
      "value": "t` + osc8 + `",
      "inherited": false,
      "inherited_from": null
    }
  },
  "attributes": {},
  "observation": {
    "kind": "object` + osc8 + `",
    "coverage": "complete` + osc8 + `",
    "source": "inventory",
    "inventory_id": "` + inventoryID + osc8 + `",
    "observed_at": "2026-11-28T10:00:00Z",
    "entry": null,
    "subtree": null,
    "exclusions": null
  },
  "registered_at": "2026-11-28T10:00:00Z",
  "updated_at": "2026-11-28T10:00:00Z"
}`,
	"/api/v1/inventories/" + inventoryID: `{
  "id": "` + inventoryID + osc8 + `",
  "storage_id": "` + bucketID + `",
  "origin": "imported` + osc8 + `",
  "files_kept": "in_place` + osc8 + `",
  "refreshable": false,
  "imported_from": "/listings` + osc8 + `",
  "status": "succeeded",
  "in_use": false,
  "location": "s3://listing` + osc8 + `",
  "anonymous": false,
  "resumable": false,
  "attempt": null,
  "attempt_started_at": null,
  "cancel_requested_at": null,
  "scope_prefix": null,
  "progress": null,
  "result": null,
  "error": null,
  "use_error": null,
  "finished_at": null,
  "created_at": "2026-11-28T10:00:00Z"
}`,
}

// TestTextViewsEscapeServerText shows each detail view of a hostile
// server's answer: no escape character reaches the text, which prints
// each osc8 escaped, and -o json writes the answer's text exactly.
func TestTextViewsEscapeServerText(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")

	routes := map[string][]standInAnswer{}
	for path, body := range hostileAnswers {
		routes["GET "+path] = []standInAnswer{ok(body)}
	}
	server, _ := serveRoutes(t, routes)
	run := func(args ...string) string {
		t.Helper()
		got := runAgainst(t, server, args...)
		got.succeeds(t, args...)
		return got.stdout
	}

	for _, view := range []struct {
		args   []string
		answer string
		texts  []string
	}{
		{[]string{"storage", "show", bucketID}, "/api/v1/storage/" + bucketID, []string{bucketID, "s3", "s3://archive", "client", "d", "team=t", inventoryID}},
		{[]string{"machine", "show", machineID}, "/api/v1/machines/" + machineID, []string{machineID, "d", "team=t"}},
		{[]string{"show", bucketID + ":key"}, "/api/v1/storage/" + bucketID + "\x1b]8;;http://x\a\n/path", []string{"d", "team=t", "object", "complete", inventoryID}},
		{[]string{"inventory", "show", inventoryID}, "/api/v1/inventories/" + inventoryID, []string{inventoryID, "imported", "s3://listing"}},
	} {
		text := run(view.args...)
		if strings.ContainsAny(text, "\x1b\a") {
			t.Errorf("%v writes a control character: %q", view.args, text)
		}
		for _, want := range view.texts {
			if !strings.Contains(text, want+osc8Shown+"\n") {
				t.Errorf("%v does not print %s escaped:\n%s", view.args, want, text)
			}
		}

		if got, want := run(append(view.args, "-o", "json")...), hostileAnswers[view.answer]+"\n"; got != want {
			t.Errorf("%v -o json writes\n%s\nwant the answer exactly:\n%s", view.args, got, want)
		}
	}
}
