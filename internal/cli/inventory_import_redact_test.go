// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestInventoryImportRefusalHidesTypedSecret: a refusal of the listing at
// a location with a credential does not echo
// it, in text or in JSON, though the command line sends the location
// cleaned to a path the server names; an ordinary filename with "@" is
// named.
func TestInventoryImportRefusalHidesTypedSecret(t *testing.T) {
	usePOSIXTargetGrammar(t)

	const importRoute = "POST /api/v1/storage/work/inventories/import"

	type locationCase struct{ typed, sent, want, wantLocation string }
	cases := []locationCase{
		{"//user:DEMO_TOKEN@host/listing", "/user:DEMO_TOKEN@host/listing", "the location", "[redacted]"},
		{"/missing@2026", "/missing@2026", "/missing@2026", "/missing@2026"},
	}
	dir, err := physicalWorkingDir()
	if err != nil {
		t.Fatal(err)
	}
	sent := "/" + strings.Trim(dir, "/") + "/HTTPS:/user:DEMO_TOKEN@host/listing"
	cases = append(cases, locationCase{
		"HTTPS://user:DEMO_TOKEN@host/listing", sent, "the location", "[redacted]",
	})

	for _, c := range cases {
		location, _ := json.Marshal(c.sent)
		message, _ := json.Marshal("no listing that Varve can read is at " + c.sent)
		refused := standInAnswer{400, `{"error": {"code": "INVALID_INVENTORY", "message": ` + string(message) + `, "details": {"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "location": ` + string(location) + `, "reason": "not_a_listing"}, "request_id": null}}`}
		server, stand := serveRoutes(t, map[string][]standInAnswer{importRoute: {refused, refused}})

		got := runAgainst(t, server, "inventory", "import", "work", c.typed)
		asJSON := runAgainst(t, server, "inventory", "import", "work", c.typed, "-o", "json")
		sent := importRoute + ` {"location":` + string(location) + `}`
		sameWrites(t, stand, sent, sent)

		got.check(t, commandRun{
			stderr: "error: no listing that Varve can read is at " + c.want + "\n",
			exit:   1,
		})

		var refusal struct {
			Error struct {
				Message string         `json:"message"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(asJSON.stderr), &refusal); err != nil || asJSON.exit != 1 || asJSON.stdout != "" {
			t.Fatalf("%s -o json: %+v (%v)", c.typed, asJSON, err)
		}
		if want := "no listing that Varve can read is at " + c.want; refusal.Error.Message != want {
			t.Errorf("%s -o json: message %q, want %q", c.typed, refusal.Error.Message, want)
		}
		if refusal.Error.Details["location"] != c.wantLocation {
			t.Errorf("%s -o json: details.location %q, want %q", c.typed, refusal.Error.Details["location"], c.wantLocation)
		}

		for _, run := range []commandRun{got, asJSON} {
			if strings.Contains(run.stdout+run.stderr, "DEMO_TOKEN") {
				t.Errorf("%s: output %+v echoes the secret", c.typed, run)
			}
		}
	}
}

// TestInventoryImportOfAFolderNotKeptToOneFilesystem: a listing of a
// folder refused as scoped because it was not kept to one filesystem
// gets the step of how to list it again, its location hidden or not.
func TestInventoryImportOfAFolderNotKeptToOneFilesystem(t *testing.T) {
	usePOSIXTargetGrammar(t)

	for _, c := range []struct{ typed, sent, want string }{
		{"/listing", "/listing", "/listing"},
		{"//user:DEMO_TOKEN@host/listing", "/user:DEMO_TOKEN@host/listing", "the location"},
	} {
		refused := standInAnswer{400, `{"error": {"code": "INVALID_INVENTORY", "message": "the listing at ` + c.sent + ` is of part of the storage, not of the whole of it", "details": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "location": "` + c.sent + `", "reason": "scoped", "cause": "not_one_filesystem"}, "request_id": null}}`}
		server, _ := serveRoutes(t, map[string][]standInAnswer{"POST /api/v1/storage/work/inventories/import": {refused}})

		runAgainst(t, server, "inventory", "import", "work", c.typed).check(t, commandRun{
			stderr: "error: the listing at " + c.want + " is of part of the storage, not of the whole of it\n" +
				"  to import it: list the folder again kept to one filesystem (swath list --one-file-system)\n",
			exit: 1,
		})
	}
}

func TestInventoryStoredLocation(t *testing.T) {
	const importRoute = "POST /api/v1/storage/work/inventories/import"
	operand := nativeFixtureURI("/runs/a")
	location := nativeFixturePath("/runs/a")
	stored := nativeFixtureQuote(location)
	item := strings.Replace(inventoryTSVItem, `"s3://example/listing?sig=PRIVATE"`, stored, 1)
	item = strings.Replace(item, `"listing_finished_at":`, `"listing_started_at":"2026-11-19T11:00:00Z","listing_finished_at":`, 1)
	row := strings.Replace(singleInventoryTSVRow, "s3://example/listing?sig=PRIVATE", strings.ReplaceAll(location, `\`, `\\`), 1)
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		importRoute:    {{201, started(item)}},
		inventoryRoute: {ok(item)},
	})

	for _, command := range []struct {
		name string
		args []string
	}{
		{"import", []string{"inventory", "import", "work", operand}},
		{"show", []string{"inventory", "show", standInInventoryID}},
	} {
		t.Run(command.name, func(t *testing.T) {
			got := runAgainst(t, server, command.args...)
			if !strings.Contains("\n"+got.stdout, "\nLocation:   "+location+"\n") {
				t.Errorf("stdout = %q, want exact Location line %q", got.stdout, "Location:   "+location)
			}
			if got.exit != 0 || got.stderr != "" || strings.Contains(got.stdout, "PRIVATE") || strings.Contains(got.stderr, "PRIVATE") {
				t.Errorf("exit %d, stdout %q, stderr %q, want success with no PRIVATE and empty stderr", got.exit, got.stdout, got.stderr)
			}
		})
		t.Run(command.name+" TSV", func(t *testing.T) {
			runAgainst(t, server, append(command.args, "-o", "tsv")...).check(t, commandRun{
				stdout: inventoryListTSVHeader + row,
			})
		})
	}
	sent := importRoute + ` {"location":` + stored + `}`
	sameWrites(t, stand, sent, sent)
}
