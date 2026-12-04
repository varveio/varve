// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"strings"
	"testing"
)

const receiptStorage = "fs_d6jc2s8fctc5g3p2m7g0"

const receiptPath = `{"storage_id":"` + receiptStorage + `","path":"runs","registered_at":"2026-08-24T12:00:00Z","description":"Benchmark outputs","tags":{"owner":"platform","lifecycle":"active"},"effective_tags":{"owner":{"value":"platform"},"lifecycle":{"value":"active"}},"attributes":{},"observation":{"kind":"directory","coverage":"full","observed_at":"2026-08-24T12:00:00Z","source":"live"}}`

const receiptFields = "Path:           work:runs\n" +
	"Description:    Benchmark outputs\n" +
	"Registered:     2026-08-24 12:00 UTC\n" +
	"Tags:           lifecycle=active\n" +
	"                owner=platform\n" +
	"Path measured:  2026-08-24 12:00 UTC, live\n" +
	"Kind:           directory\n" +
	"Coverage:       full\n"

var receiptPathWithoutDescription = strings.Replace(receiptPath, `"description":"Benchmark outputs"`, `"description":null`, 1)

var receiptFieldsWithoutDescription = strings.Replace(receiptFields, "Description:    Benchmark outputs\n", "", 1)

func TestRegistrationTableReceiptRendersObservation(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/work": {ok(standInStorage)},
		"POST /api/v1/storage/" + receiptStorage + "/paths": {
			{http.StatusCreated, `{"created":true,"changed":true,"registration":` + receiptPath + `,"refresh":{"outcome":"succeeded","source":"live"}}`},
			ok(`{"created":false,"changed":false,"registration":` + receiptPath + `,"refresh":{"outcome":"skipped"}}`),
		},
	})

	runAgainst(t, server, "register", "work:runs").check(t, commandRun{
		stdout: "Registered work:runs\n" + receiptFields,
	})
	runAgainst(t, server, "register", "work:runs").check(t, commandRun{
		stdout: "work:runs is already registered\n" + receiptFields,
	})
}

func TestMetadataMutationTableReceiptRendersCompleteState(t *testing.T) {
	for _, args := range [][]string{
		{"tag", "work:runs", "owner=platform"},
		{"edit", "work:runs", "--remove-attr", "stage"},
		{"untag", "work:runs", "project"},
		{"edit", "work:runs", "--remove-description"},
	} {
		t.Run(args[0]+"/"+args[2], func(t *testing.T) {
			path := receiptPath
			fields := receiptFields
			if args[2] == "--remove-description" {
				path = receiptPathWithoutDescription
				fields = receiptFieldsWithoutDescription
			}
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInStorage)},
				"PATCH /api/v1/storage/" + receiptStorage + "/path": {
					ok(`{"changed":true,"registration":` + path + `,"refresh":{"outcome":"skipped"}}`),
				},
			})

			runAgainst(t, server, args...).check(t, commandRun{stdout: "Updated work:runs\n" + fields})
		})
	}
}
