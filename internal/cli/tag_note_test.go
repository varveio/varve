// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"strings"
	"testing"
)

func TestTagReceiptNamesTheFilesystemsBelow(t *testing.T) {
	const storageList = "GET /api/v1/storage"
	const machine = "mch_d6jc2rofctc5g3p2m7f0"
	const target = `{"id":"` + receiptStorage + `","slug":"work","kind":"filesystem","filesystem":{"machine_id":"` + machine + `","path":"/data"}}`
	const mounts = `{"items":[
		{"id":"fs_d6jc2s8fctc5g3p2m7g1","kind":"filesystem","filesystem":{"machine_id":"` + machine + `","path":"/data/archive/z"}},
		{"id":"fs_d6jc2s8fctc5g3p2m7g2","slug":"neighbor","kind":"filesystem","filesystem":{"machine_id":"` + machine + `","path":"/data/archive2"}},
		{"id":"fs_d6jc2s8fctc5g3p2m7g3","slug":"remote","kind":"filesystem","filesystem":{"machine_id":"mch_d6jc2rofctc5g3p2m7f1","path":"/data/archive/a"}},
		` + target + `,
		{"id":"fs_d6jc2s8fctc5g3p2m7g4","slug":"scratch","kind":"filesystem","filesystem":{"machine_id":"` + machine + `","path":"/data/archive"}}
	]}`
	const note = "note: the tags of work:archive do not reach the Filesystems under it: scratch:, devbox:/data/archive/z\n"

	path := strings.ReplaceAll(receiptPath, "runs", "archive")
	result := `{"changed":true,"registration":` + path + `,"refresh":{"outcome":"skipped"}}`
	stdout := "Updated work:archive\n" + strings.ReplaceAll(receiptFields, "runs", "archive")
	registrationPrefix, _, _ := strings.Cut(path, `"observation":`)
	resultWithoutObservation := `{"changed":true,"registration":` + registrationPrefix + `"observation":null},"refresh":{"outcome":"skipped"}}`
	stdoutPrefix, _, _ := strings.Cut(stdout, "Path measured:")
	stdoutWithoutObservation := stdoutPrefix + "Path measured:  never\n"

	// -o json prints the answer as it was sent, indented.
	const jsonOutput = "{\n" +
		"  \"changed\": true,\n" +
		"  \"registration\": {\n" +
		"    \"storage_id\": \"fs_d6jc2s8fctc5g3p2m7g0\",\n" +
		"    \"path\": \"archive\",\n" +
		"    \"registered_at\": \"2026-08-24T12:00:00Z\",\n" +
		"    \"description\": \"Benchmark outputs\",\n" +
		"    \"tags\": {\n" +
		"      \"owner\": \"platform\",\n" +
		"      \"lifecycle\": \"active\"\n" +
		"    },\n" +
		"    \"effective_tags\": {\n" +
		"      \"owner\": {\n" +
		"        \"value\": \"platform\"\n" +
		"      },\n" +
		"      \"lifecycle\": {\n" +
		"        \"value\": \"active\"\n" +
		"      }\n" +
		"    },\n" +
		"    \"attributes\": {},\n" +
		"    \"observation\": {\n" +
		"      \"kind\": \"directory\",\n" +
		"      \"coverage\": \"full\",\n" +
		"      \"observed_at\": \"2026-08-24T12:00:00Z\",\n" +
		"      \"source\": \"live\"\n" +
		"    }\n" +
		"  },\n" +
		"  \"refresh\": {\n" +
		"    \"outcome\": \"skipped\"\n" +
		"  }\n" +
		"}\n"

	for _, tc := range []struct {
		name, target   string
		result         string
		args           []string
		list           standInAnswer
		listCalls      int
		stdout, stderr string
	}{
		{"tag", target, result, []string{"tag", "work:archive", "owner=platform"}, ok(mounts), 1, stdout, note},
		{"no refresh", target, resultWithoutObservation, []string{"tag", "work:archive", "owner=platform", "--no-refresh"}, ok(mounts), 1, stdoutWithoutObservation, note},
		{"edit", target, result, []string{"edit", "work:archive", "--tag", "owner=platform"}, ok(mounts), 1, stdout, note},
		{"list failure", target, result, []string{"tag", "work:archive", "owner=platform"}, refusal(http.StatusInternalServerError, "INTERNAL", "{}"), 1, stdout, ""},
		{"json", target, result, []string{"tag", "work:archive", "owner=platform", "-o", "json"}, ok(mounts), 0, jsonOutput, ""},
		{"removal", target, result, []string{"edit", "work:archive", "--remove-tag", "project"}, ok(mounts), 0, stdout, ""},
		{"bucket", `{"id":"` + receiptStorage + `","slug":"work","kind":"bucket","reader":"server"}`, result, []string{"tag", "work:archive", "owner=platform"}, ok(mounts), 0, stdout, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work":                          {ok(tc.target)},
				"PATCH /api/v1/storage/" + receiptStorage + "/path": {ok(tc.result)},
				storageList:                       {tc.list},
				"GET /api/v1/machines/" + machine: {ok(standInMachine)},
			})
			runAgainst(t, server, tc.args...).check(t, commandRun{stdout: tc.stdout, stderr: tc.stderr})

			if got := len(stand.queries(storageList)); got != tc.listCalls {
				t.Errorf("listStorage calls = %d, want %d", got, tc.listCalls)
			}
		})
	}
}
