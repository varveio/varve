// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"testing"
)

// TestMachineEditDetailReceipt checks the patch machine edit sends for the
// record's own machine and its receipt: "Updated SLUG", then the machine's
// details as machine show prints them, a control character escaped.
func TestMachineEditDetailReceipt(t *testing.T) {
	const machine = `{"created_at":"2026-11-24T03:10:00.000000000Z","description":"Line one` + "‮" + `Line two","filesystem_count":0,"id":"mch_d6jc2rofctc5g3p2m7f0","slug":"devbox","tags":{"owner":"dana"},"updated_at":"2026-11-24T03:12:00.000000000Z"}`
	const details = "Slug:         devbox\n" +
		"ID:           mch_d6jc2rofctc5g3p2m7f0\n" +
		"Description:  Line one\\u{202E}Line two\n" +
		"Tags:         owner=dana\n" +
		"Filesystems:  0\n" +
		"Added:        2026-11-24 03:10 UTC\n" +
		"Updated:      2026-11-24 03:12 UTC\n"
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"PATCH /api/v1/record/machine": {ok(machine)},
		"GET /api/v1/record":           {ok(`{"own_machine":` + machine + `}`)},
	})

	runAgainst(t, server, "machine", "edit", "--slug", "devbox", "--description", "Line one‮Line two", "--tag", "owner=dana").check(t, commandRun{stdout: "Updated devbox\n" + details})
	sameWrites(t, stand, `PATCH /api/v1/record/machine {"description":"Line one`+"‮"+`Line two","slug":"devbox","tags":{"owner":"dana"}}`)
	runAgainst(t, server, "machine", "show").check(t, commandRun{stdout: details})
}

// TestMachineAddReceipts checks the request and receipt of adding a machine,
// and of adding it again. A differing repeat is refused with the server's
// sentence. The machine added is not shown as the record's own.
func TestMachineAddReceipts(t *testing.T) {
	const machine = `{"created_at":"2026-11-24T03:10:00.000000000Z","description":"The build sandbox","filesystem_count":0,"id":"mch_d6jc2v8fctc5g3p2m7k0","slug":"sandbox","tags":{"owner":"dana"},"updated_at":"2026-11-24T03:10:00.000000000Z"}`
	const details = "Slug:         sandbox\n" +
		"ID:           mch_d6jc2v8fctc5g3p2m7k0\n" +
		"Description:  The build sandbox\n" +
		"Tags:         owner=dana\n" +
		"Filesystems:  0\n" +
		"Added:        2026-11-24 03:10 UTC\n" +
		"Updated:      2026-11-24 03:10 UTC\n"
	const conflict = `{"error":{"code":"MACHINE_CONFLICT","details":{"field":"description","machine_id":"mch_d6jc2v8fctc5g3p2m7k0"},"message":"the machine sandbox is recorded already, and its description is not the one given","request_id":null}}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/machines": {
			{http.StatusCreated, `{"created":true,"machine":` + machine + `}`},
			ok(`{"created":false,"machine":` + machine + `}`),
			{http.StatusConflict, conflict},
		},
		"GET /api/v1/machines/sandbox": {ok(machine)},
		"GET /api/v1/record":           {ok(`{"own_machine":null}`)},
	})
	add := []string{"machine", "add", "sandbox", "-d", "The build sandbox", "--tag", "owner=dana"}

	runAgainst(t, server, add...).check(t, commandRun{stdout: "Added machine sandbox\n" + details})
	runAgainst(t, server, "machine", "show", "sandbox").check(t, commandRun{stdout: details})
	runAgainst(t, server, add...).check(t, commandRun{stdout: "Machine sandbox is already added\n" + details})
	runAgainst(t, server, "machine", "add", "sandbox", "-d", "Another").check(t, commandRun{
		exit:   1,
		stderr: "error: the machine sandbox is recorded already, and its description is not the one given\n",
	})
	sameWrites(t, stand,
		`POST /api/v1/machines {"description":"The build sandbox","slug":"sandbox","tags":{"owner":"dana"}}`,
		`POST /api/v1/machines {"description":"The build sandbox","slug":"sandbox","tags":{"owner":"dana"}}`,
		`POST /api/v1/machines {"description":"Another","slug":"sandbox"}`,
	)

	runAgainst(t, server, "machine", "show").check(t, commandRun{
		exit: 1,
		stderr: "error: this record has no machine yet\n  to name it: varve machine edit --slug SLUG\n" +
			"  to name the machine this command runs on: VARVE_MACHINE=SLUG\n",
	})
}

// TestTagSetAndRemoved sets and removes one key in one call of each command
// that edits tags: each refuses it alike, before any request.
func TestTagSetAndRemoved(t *testing.T) {
	server, stand := serveRoutes(t, nil)
	for command, operand := range map[string][]string{
		"edit":               {"edit", "work:"},
		"storage edit":       {"storage", "edit", "work"},
		"machine edit":       {"machine", "edit", "lab"},
		"cloud-account edit": {"cloud-account", "edit", "lab"},
	} {
		args := append(operand, "--tag", "team=core", "--remove-tag", "team")
		runAgainst(t, server, args...).check(t, commandRun{
			stderr: "error: --tag and --remove-tag cannot be used together\n  see: varve " + command + " --help\n",
			exit:   2,
		})
	}
	if len(stand.sent) != 0 {
		t.Errorf("sent %v, want no request", stand.sent)
	}
}
