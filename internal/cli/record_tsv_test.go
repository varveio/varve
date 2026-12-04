// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

func checkRecordTSV(t *testing.T, collection, item string, routes map[string][]standInAnswer, commands ...[]string) {
	t.Helper()
	routes["GET /api/v1/"+collection] = []standInAnswer{ok(`{"items":[` + item + `],"next_cursor":null,"total":1}`)}
	server, _ := serveRoutes(t, routes)

	list := runAgainst(t, server, commands[0][0], "list", "-o", "tsv")
	header, row, found := strings.Cut(list.stdout, "\n")
	if list.exit != 0 || list.stderr != "" || !found || header == "" || row == "\n" || strings.Count(row, "\n") != 1 || !strings.HasSuffix(row, "\n") {
		t.Fatalf("list must print a header and one row, got %+v", list)
	}
	runAgainst(t, server, commands[0][0], "list", "-o", "tsv", "--no-header").check(t, commandRun{stdout: row})
	for _, args := range commands {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			args = append(args, "-o", "tsv")
			runAgainst(t, server, args...).check(t, commandRun{stdout: list.stdout})
			runAgainst(t, server, append(args, "--no-header")...).check(t, commandRun{stdout: row})
		})
	}
}

func TestStorageRecordTSVMatchesList(t *testing.T) {
	checkRecordTSV(t, "storage", standInWork, map[string][]standInAnswer{
		"POST /api/v1/storage":             {{201, `{"created":true,"storage":` + standInWork + `}`}, ok(`{"created":false,"storage":` + standInWork + `}`)},
		"GET /api/v1/storage/work":         {ok(standInWork)},
		"PATCH /api/v1/storage/work":       {ok(standInWork)},
		"POST /api/v1/storage/work/marker": {ok(`{"marker":{"outcome":"written","path":"/mnt/work/.varveio-fs"},"storage":` + standInWork + `}`)},
	},
		[]string{"storage", "add", "/mnt/work"},
		[]string{"storage", "edit", "work", "--slug", "work"},
		[]string{"storage", "show", "work"},
		[]string{"storage", "write-marker", "work"},
	)

	t.Run("bucket", func(t *testing.T) {
		const bucket = `{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","protocol":"s3","uri":"s3://audit-bucket","settings":{"region":"us-east-1"}}`
		checkRecordTSV(t, "storage", bucket, map[string][]standInAnswer{
			"POST /api/v1/storage":          {{201, `{"created":true,"storage":` + bucket + `}`}, ok(`{"created":false,"storage":` + bucket + `}`)},
			"GET /api/v1/storage/archive":   {ok(bucket)},
			"PATCH /api/v1/storage/archive": {ok(bucket)},
		},
			[]string{"storage", "add", "s3://audit-bucket", "--slug", "archive", "--s3-region", "us-east-1"},
			[]string{"storage", "edit", "archive", "--slug", "archive"},
			[]string{"storage", "show", "archive"},
		)
	})
}

func TestMachineRecordTSVMatchesList(t *testing.T) {
	checkRecordTSV(t, "machines", standInMachine, map[string][]standInAnswer{
		"GET /api/v1/record":            {ok(`{"own_machine":` + standInMachine + `}`)},
		"PATCH /api/v1/record/machine":  {ok(standInMachine)},
		"GET /api/v1/machines/devbox":   {ok(standInMachine)},
		"PATCH /api/v1/machines/devbox": {ok(standInMachine)},
	},
		[]string{"machine", "edit", "--slug", "devbox"},
		[]string{"machine", "edit", "devbox", "--slug", "devbox"},
		[]string{"machine", "show"},
		[]string{"machine", "show", "devbox"},
	)
}

func TestCloudAccountRecordTSVMatchesList(t *testing.T) {
	const account = `{"id":"ca_d6jc2s8fctc5g3p2m7g0","slug":"lab","name":"Lab","provider":"aws","bucket_count":0}`
	checkRecordTSV(t, "cloud-accounts", account, map[string][]standInAnswer{
		"POST /api/v1/cloud-accounts":       {{201, `{"created":true,"cloud_account":` + account + `}`}, ok(`{"created":false,"cloud_account":` + account + `}`)},
		"GET /api/v1/cloud-accounts/lab":    {ok(account)},
		"PATCH /api/v1/cloud-accounts/lab":  {ok(account)},
		"DELETE /api/v1/cloud-accounts/lab": {ok(account)},
	},
		[]string{"cloud-account", "add", "Lab", "--provider", "aws", "--slug", "lab"},
		[]string{"cloud-account", "edit", "lab", "--name", "Lab"},
		[]string{"cloud-account", "show", "lab"},
		[]string{"cloud-account", "remove", "lab"},
	)
}
