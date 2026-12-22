// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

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
