// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

func TestRefreshPrintsCompleteReceipt(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/work": {ok(standInStorage)},
		"POST /api/v1/storage/" + receiptStorage + "/path/refresh": {
			ok(`{"source":"live","registration":` + receiptPath + `,"updated_count":2,"unchanged_count":1,"unchanged":[{"path":"runs/a","reason":"superseded"}]}`),
		},
	})
	runAgainst(t, server, "refresh", "work:runs").check(t, commandRun{
		stdout: "Refreshed work:runs\n" + receiptFields,
		stderr: "note: 1 registered path under it kept what they had\n",
	})
}
