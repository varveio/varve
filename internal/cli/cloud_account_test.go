// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// TestCloudAccountReceipts checks the request cloud-account add sends and
// the receipts of add, of an add of an account recorded already, and of
// remove: a first line, then the account's details as show prints them;
// with -o json, add prints its answer.
func TestCloudAccountReceipts(t *testing.T) {
	const account = `{"aws":{"profile":"prod-read"},"bucket_count":0,"created_at":"2026-11-24T03:10:00.000000000Z","description":null,"id":"ca_d6jc2s8fctc5g3p2m7g0","name":"Production","provider":"aws","provider_account_id":"123456789012","slug":"prod","tags":{},"updated_at":"2026-11-24T03:12:00.000000000Z"}`
	const details = "Slug:        prod\n" +
		"ID:          ca_d6jc2s8fctc5g3p2m7g0\n" +
		"Name:        Production\n" +
		"Provider:    aws\n" +
		"Account ID:  123456789012\n" +
		"Profile:     prod-read\n" +
		"Buckets:     0\n" +
		"Added:       2026-11-24 03:10 UTC\n" +
		"Updated:     2026-11-24 03:12 UTC\n"
	add := []string{"cloud-account", "add", "Production", "--provider", "aws", "--slug", "prod", "--account-id", "123456789012", "--s3-profile", "prod-read"}
	const sentAdd = `POST /api/v1/cloud-accounts {"aws":{"profile":"prod-read"},"name":"Production","provider":"aws","provider_account_id":"123456789012","slug":"prod"}`

	// -o json prints the answer of add as it was sent, indented.
	const added = "{\n" +
		"  \"created\": true,\n" +
		"  \"cloud_account\": {\n" +
		"    \"aws\": {\n" +
		"      \"profile\": \"prod-read\"\n" +
		"    },\n" +
		"    \"bucket_count\": 0,\n" +
		"    \"created_at\": \"2026-11-24T03:10:00.000000000Z\",\n" +
		"    \"description\": null,\n" +
		"    \"id\": \"ca_d6jc2s8fctc5g3p2m7g0\",\n" +
		"    \"name\": \"Production\",\n" +
		"    \"provider\": \"aws\",\n" +
		"    \"provider_account_id\": \"123456789012\",\n" +
		"    \"slug\": \"prod\",\n" +
		"    \"tags\": {},\n" +
		"    \"updated_at\": \"2026-11-24T03:12:00.000000000Z\"\n" +
		"  }\n" +
		"}\n"

	for _, c := range []struct {
		name   string
		args   []string
		routes map[string][]standInAnswer
		stdout string
		write  string
	}{
		{"add", add, map[string][]standInAnswer{"POST /api/v1/cloud-accounts": {{http.StatusCreated, `{"created":true,"cloud_account":` + account + `}`}}}, "Added cloud account prod\n" + details, sentAdd},
		{"add again", add, map[string][]standInAnswer{"POST /api/v1/cloud-accounts": {ok(`{"created":false,"cloud_account":` + account + `}`)}}, "Cloud account prod is already added\n" + details, sentAdd},
		{"add -o json", slices.Concat(add, []string{"-o", "json"}), map[string][]standInAnswer{"POST /api/v1/cloud-accounts": {{http.StatusCreated, `{"created":true,"cloud_account":` + account + `}`}}}, added, sentAdd},
		{"show", []string{"cloud-account", "show", "prod"}, map[string][]standInAnswer{"GET /api/v1/cloud-accounts/prod": {ok(account)}}, details, ""},
		{"remove", []string{"cloud-account", "remove", "prod"}, map[string][]standInAnswer{
			"GET /api/v1/cloud-accounts/prod":    {ok(account)},
			"DELETE /api/v1/cloud-accounts/prod": {ok(account)},
		}, "Removed cloud account prod\n" + details, "DELETE /api/v1/cloud-accounts/prod"},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, c.routes)
			runAgainst(t, server, c.args...).check(t, commandRun{stdout: c.stdout})
			if c.write == "" {
				sameWrites(t, stand)
				return
			}
			sameWrites(t, stand, c.write)
		})
	}
}

// TestCloudAccountResolvesDisplayName checks how each command that takes a
// CLOUD_ACCOUNT resolves it: a slug or an ID that names an account is that
// account, even where another's display name is that word; anything else
// is the one account whose display name matches it exactly, case and all;
// a display name that two accounts share names none.
func TestCloudAccountResolvesDisplayName(t *testing.T) {
	const (
		slugTarget = `{"id":"ca_d6jc2s8fctc5g3p2m7a0","slug":"slug-target","name":"Slug target","provider":"aws","bucket_count":0}`
		slugShadow = `{"id":"ca_d6jc2s8fctc5g3p2m7b0","slug":"slug-shadow","name":"slug-target","provider":"aws","bucket_count":0}`
		idTarget   = `{"id":"ca_d6jc2s8fctc5g3p2m7c0","slug":"id-target","name":"ID target","provider":"aws","bucket_count":0}`
		idShadow   = `{"id":"ca_d6jc2s8fctc5g3p2m7d0","slug":"id-shadow","name":"ca_d6jc2s8fctc5g3p2m7c0","provider":"aws","bucket_count":0}`
		nameTarget = `{"id":"ca_d6jc2s8fctc5g3p2m7e0","slug":"name-target","name":"Exact Display Name","provider":"aws","bucket_count":0}`
		caseShadow = `{"id":"ca_d6jc2s8fctc5g3p2m7f0","slug":"case-variant","name":"exact display name","provider":"aws","bucket_count":0}`
		sharedOne  = `{"id":"ca_d6jc2s8fctc5g3p2m7g0","slug":"shared-one","name":"Shared Name","provider":"aws","bucket_count":0}`
		sharedTwo  = `{"id":"ca_d6jc2s8fctc5g3p2m7h0","slug":"shared-two","name":"Shared Name","provider":"aws","bucket_count":0}`
		accounts   = "/api/v1/cloud-accounts"
	)
	routes := map[string][]standInAnswer{
		"GET " + accounts: {ok(`{"items":[` + strings.Join([]string{caseShadow, idShadow, slugShadow, sharedOne, sharedTwo, nameTarget, slugTarget, idTarget}, ",") + `],"next_cursor":null,"total":8}`)},
	}
	for _, account := range []struct{ route, body string }{
		{"slug-target", slugTarget},
		{"ca_d6jc2s8fctc5g3p2m7c0", idTarget},
		{"ca_d6jc2s8fctc5g3p2m7e0", nameTarget},
	} {
		for _, method := range []string{"GET", "PATCH", "DELETE"} {
			routes[method+" "+accounts+"/"+account.route] = []standInAnswer{ok(account.body)}
		}
	}

	for _, command := range []string{"show", "edit", "remove"} {
		argsFor := func(operand string) []string {
			args := []string{"cloud-account", command, operand, "-o", "json"}
			if command == "edit" {
				args = append(args, "--description", "edited")
			}
			return args
		}

		for _, c := range []struct {
			operand string
			read    string // the first request, which resolves operand
			target  string // the route of the account resolved
		}{
			{"slug-target", "GET " + accounts + "/slug-target", accounts + "/slug-target"},
			{"ca_d6jc2s8fctc5g3p2m7c0", "GET " + accounts + "/ca_d6jc2s8fctc5g3p2m7c0", accounts + "/ca_d6jc2s8fctc5g3p2m7c0"},
			{"Exact Display Name", "GET " + accounts, accounts + "/ca_d6jc2s8fctc5g3p2m7e0"},
		} {
			t.Run(command+" "+c.operand, func(t *testing.T) {
				server, stand := serveRoutes(t, routes)
				got := runAgainst(t, server, argsFor(c.operand)...)
				if got.exit != 0 || got.stderr != "" {
					t.Fatalf("exit %d, stderr %q", got.exit, got.stderr)
				}

				want := []string{c.read}
				switch command {
				case "show":
					if c.read == "GET "+accounts {
						want = append(want, "GET "+c.target)
					}
				case "edit":
					want = append(want, "PATCH "+c.target)
				case "remove":
					want = append(want, "DELETE "+c.target)
				}
				var sent []string
				for _, request := range stand.sent {
					sent = append(sent, request.route)
				}
				if !slices.Equal(sent, want) {
					t.Errorf("sent %q, want %q", sent, want)
				}
			})
		}

		t.Run(command+" a shared name", func(t *testing.T) {
			server, stand := serveRoutes(t, routes)
			args := argsFor("Shared Name")
			args[4] = "table"
			runAgainst(t, server, args...).check(t, commandRun{
				stderr: "error: no cloud account is called \"Shared Name\"\n  to see what is recorded: varve cloud-account list\n",
				exit:   1,
			})
			sameWrites(t, stand)
		})
	}
}
