// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/service"
)

// TestCloudAccountDetailReceipts checks the exact messages and account details
// when adding, re-adding, and removing a cloud account.
func TestCloudAccountDetailReceipts(t *testing.T) {
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := noteSession(t, home)
	add := []string{"cloud-account", "add", "Production", "--provider", "aws", "--slug", "prod", "--account-id", "123456789012", "--s3-profile", "prod-read"}
	var details string
	for i, tc := range []struct {
		args []string
		line string
	}{
		{add, "Added cloud account prod"},
		{add, "Cloud account prod is already added"},
		{[]string{"cloud-account", "remove", "prod"}, "Removed cloud account prod"},
	} {
		stdout, stderr, exit := run(tc.args...)
		if i == 0 {
			show := noteSession(t, home)
			body, showStderr, showExit := show("cloud-account", "show", "prod", "-o", "json")
			if showExit != 0 || showStderr != "" {
				t.Fatalf("show: exit %d, stdout %q, stderr %q", showExit, body, showStderr)
			}
			var account apiv1.CloudAccount
			if err := json.Unmarshal([]byte(body), &account); err != nil {
				t.Fatal(err)
			}
			const minute = "2006-01-02 15:04 UTC"
			details = fmt.Sprintf(`Slug:        prod
ID:          %s
Name:        Production
Provider:    aws
Account ID:  123456789012
Profile:     prod-read
Buckets:     0
Added:       %s
Updated:     %s
`, account.ID, account.CreatedAt.Time.UTC().Format(minute), account.UpdatedAt.Time.UTC().Format(minute))
		}

		want := tc.line + "\n" + details
		if exit != 0 || stderr != "" || stdout != want {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want exit 0, stdout %q, empty stderr", tc.args, exit, stdout, stderr, want)
		}
	}
}

// TestCloudAccountResolvesDisplayName checks operand precedence and exact
// display-name matching for every command that takes a CLOUD_ACCOUNT.
func TestCloudAccountResolvesDisplayName(t *testing.T) {
	for _, command := range []string{"show", "edit", "remove"} {
		t.Run(command, func(t *testing.T) {
			run := noteSession(t, service.Home(filepath.Join(t.TempDir(), "home")))
			runOK := func(args ...string) string {
				t.Helper()
				out, stderr, exit := run(args...)
				if exit != 0 || stderr != "" {
					t.Fatalf("%v: exit %d, stdout %q, stderr %q", args, exit, out, stderr)
				}
				return out
			}
			add := func(name, slug string) string {
				t.Helper()
				out := runOK("cloud-account", "add", name, "--provider", "aws", "--slug", slug, "-o", "json")
				var result apiv1.CreateCloudAccountResult
				if err := json.Unmarshal([]byte(out), &result); err != nil {
					t.Fatal(err)
				}
				return result.CloudAccount.ID
			}

			add("Slug target", "slug-target")
			add("slug-target", "slug-shadow")
			id := add("ID target", "id-target")
			add(id, "id-shadow")
			add("Exact Display Name", "name-target")
			add("exact display name", "case-variant")
			add("Shared Name", "shared-one")
			add("Shared Name", "shared-two")

			argsFor := func(operand string) []string {
				args := []string{"cloud-account", command, operand}
				if command == "edit" {
					args = append(args, "--description", "edited")
				}
				return args
			}
			if out, stderr, exit := run(append(argsFor("Shared Name"), "-o", "table")...); exit != 1 || out != "" || stderr != "error: no cloud account is called \"Shared Name\"\n  to see what is recorded: varve cloud-account list\n" {
				t.Errorf("ambiguous name: exit %d, stdout %q, stderr %q", exit, out, stderr)
			}

			for _, tc := range []struct {
				operand string
				slug    string
			}{
				{"slug-target", "slug-target"},
				{id, "id-target"},
				{"Exact Display Name", "name-target"},
			} {
				out, stderr, exit := run(append(argsFor(tc.operand), "-o", "json")...)
				if exit != 0 || stderr != "" {
					t.Errorf("%s %q: exit %d, stdout %q, stderr %q; want account %q", command, tc.operand, exit, out, stderr, tc.slug)
					continue
				}
				var account apiv1.CloudAccount
				if err := json.Unmarshal([]byte(out), &account); err != nil {
					t.Fatal(err)
				}
				if account.Slug != tc.slug {
					t.Errorf("%s %q resolved to %q, want %q", command, tc.operand, account.Slug, tc.slug)
				}
			}
		})
	}
}
