// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"regexp"
	"strings"
	"testing"
)

// TestMachineListAndFilesystemShowMarkTheServersMachine checks the columns
// of machine list, the ID and tags with -o wide alone, and that machine
// list and storage show mark the record's own machine, through a server
// the server's, and no other.
func TestMachineListAndFilesystemShowMarkTheServersMachine(t *testing.T) {
	const ownID = "mch_d6jc2rofctc5g3p2m7f0"
	const otherID = "mch_d6jc2rofctc5g3p2m7g0"
	const otherMachine = `{"id":"` + otherID + `","slug":"other"}`
	work := strings.Replace(standInWork, `"path":`, `"machine_id":"`+ownID+`","path":`, 1)
	remote := strings.ReplaceAll(strings.ReplaceAll(work, ownID, otherID), "work", "remote")
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":              {ok(`{"own_machine":` + standInMachine + `}`)},
		"GET /api/v1/machines":            {ok(`{"items":[` + standInMachine + "," + otherMachine + `],"total":2,"next_cursor":null}`)},
		"GET /api/v1/machines/" + ownID:   {ok(standInMachine)},
		"GET /api/v1/machines/" + otherID: {ok(otherMachine)},
		"GET /api/v1/machines/other":      {ok(otherMachine)},
		"GET /api/v1/storage/work":        {ok(work)},
		"GET /api/v1/storage/remote":      {ok(remote)},
	})
	runAgainst(t, server, "machine", "list").check(t, commandRun{
		stdout: "SLUG                           FILESYSTEMS  DESCRIPTION\n" +
			"devbox (the server's machine)            0  \n" +
			"other                                    0  \n",
	})
	runAgainst(t, server, "machine", "list", "-o", "wide").check(t, commandRun{
		stdout: "SLUG                           FILESYSTEMS  DESCRIPTION  ID                        TAGS\n" +
			"devbox (the server's machine)            0               " + ownID + "  \n" +
			"other                                    0               " + otherID + "  \n",
	})
	runAgainst(t, server, "machine", "list", "-o", "tsv").check(t, commandRun{
		stdout: "slug\tfilesystem_count\tdescription\tid\ttags\ndevbox\t0\t\\N\t" + ownID + "\t\\N\nother\t0\t\\N\t" + otherID + "\t\\N\n",
	})
	for _, test := range []struct{ storage, machine string }{
		{"work", "devbox (the server's machine)"},
		{"remote", "other"},
	} {
		got := runAgainst(t, server, "storage", "show", test.storage)
		want := regexp.MustCompile(`(?m)^Machine: +` + regexp.QuoteMeta(test.machine) + `$`)
		if got.exit != 0 || got.stderr != "" || !want.MatchString(got.stdout) {
			t.Errorf("storage show %s must print Machine: %s: %+v", test.storage, test.machine, got)
		}
	}

	t.Setenv(machineVariable, "other")
	got := runAgainst(t, server, "machine", "list")
	if got.exit != 0 || !strings.Contains(got.stdout, "devbox (the server's machine)") || !strings.Contains(got.stdout, "\nother (this machine)") {
		t.Errorf("machine list with VARVE_MACHINE=other must mark other as this machine: %+v", got)
	}
	for _, test := range []struct{ storage, machine string }{
		{"work", "devbox (the server's machine)"},
		{"remote", "other (this machine)"},
	} {
		got := runAgainst(t, server, "storage", "show", test.storage)
		want := regexp.MustCompile(`(?m)^Machine: +` + regexp.QuoteMeta(test.machine) + `$`)
		if got.exit != 0 || !want.MatchString(got.stdout) {
			t.Errorf("storage show %s with VARVE_MACHINE=other must print Machine: %s: %+v", test.storage, test.machine, got)
		}
	}
}
