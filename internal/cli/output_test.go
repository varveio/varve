// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

// storageListTSVHeader is the header storage list -o tsv prints.
const storageListTSVHeader = "slug\tkind\turi\tdescription\tid\tfilesystem.machine_id\tprotocol\tlive_listing\tinventory_id\ttags\tregion\tendpoint_url\ts3.profile\tcloud_account_id\tfilesystem.marker_required\tcreated_at\tupdated_at\tstorage_account\tpath_style\tredundancy\taccount_kind\tinventory_retention\tinventory_use.manifest_digest\tinventory_use.published_at\tinventory_use.put_in_use_at\treader\n"

// checkRecordTSV checks that list prints item as header and row in TSV,
// the row alone with --no-header, and that every command of commands,
// which each print one record, prints it as list prints its rows.
func checkRecordTSV(t *testing.T, collection, item, header, row string, routes map[string][]standInAnswer, commands ...[]string) {
	t.Helper()
	routes["GET /api/v1/"+collection] = []standInAnswer{ok(`{"items":[` + item + `],"next_cursor":null,"total":1}`)}
	server, _ := serveRoutes(t, routes)

	runAgainst(t, server, commands[0][0], "list", "-o", "tsv").check(t, commandRun{stdout: header + row})
	runAgainst(t, server, commands[0][0], "list", "-o", "tsv", "--no-header").check(t, commandRun{stdout: row})
	for _, args := range commands {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			args = append(args, "-o", "tsv")
			runAgainst(t, server, args...).check(t, commandRun{stdout: header + row})
			runAgainst(t, server, append(args, "--no-header")...).check(t, commandRun{stdout: row})
		})
	}
}

func TestStorageRecordTSVMatchesList(t *testing.T) {
	checkRecordTSV(t, "storage", standInWork, storageListTSVHeader,
		"work\tfilesystem\t\t\\N\tfs_d6jc2s8fctc5g3p2m7g0\t\t\\N\tfalse\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\tfalse\t0001-01-01T00:00:00.000000000Z\t0001-01-01T00:00:00.000000000Z\t\\N\t\\N\t\\N\t\\N\ttwo\t\\N\t\\N\t\\N\t\\N\n",
		map[string][]standInAnswer{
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
		const bucket = `{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","reader":"client","protocol":"s3","uri":"s3://audit-bucket","settings":{"region":"us-east-1"}}`
		checkRecordTSV(t, "storage", bucket, storageListTSVHeader,
			"archive\tbucket\ts3://audit-bucket\t\\N\tbk_d6jc2u0fctc5g3p2m7hg\t\\N\ts3\tfalse\t\\N\t\\N\tus-east-1\t\\N\t\\N\t\\N\t\\N\t0001-01-01T00:00:00.000000000Z\t0001-01-01T00:00:00.000000000Z\t\\N\tfalse\t\\N\t\\N\t\t\\N\t\\N\t\\N\tclient\n",
			map[string][]standInAnswer{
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
	checkRecordTSV(t, "machines", standInMachine, "slug\tfilesystem_count\tdescription\tid\ttags\n", "devbox\t0\t\\N\tmch_d6jc2rofctc5g3p2m7f0\t\\N\n",
		map[string][]standInAnswer{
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
	checkRecordTSV(t, "cloud-accounts", account, "slug\tname\tprovider\tprovider_account_id\tbucket_count\tid\taws.profile\tdescription\ttags\n", "lab\tLab\taws\t\\N\t0\tca_d6jc2s8fctc5g3p2m7g0\t\\N\t\\N\t\\N\n",
		map[string][]standInAnswer{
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
