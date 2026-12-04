// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/service"
)

func TestMachineEditDetailReceipt(t *testing.T) {
	run := noteSession(t, service.Home(filepath.Join(t.TempDir(), "home")))
	stdout, stderr, exit := run("machine", "edit", "--slug", "devbox", "--description", "Line one\u202eLine two", "--tag", "owner=dana")
	if exit != 0 || stderr != "" || !strings.HasPrefix(stdout, "Updated devbox\n") {
		t.Fatalf("edit: exit %d, stdout %q, stderr %q", exit, stdout, stderr)
	}

	details, stderr, exit := run("machine", "show")
	if exit != 0 || stderr != "" || details == "" || strings.ContainsRune(details, '\u202e') {
		t.Fatalf("show: exit %d, stdout %q, stderr %q", exit, details, stderr)
	}
	if stdout != "Updated devbox\n"+details {
		t.Errorf("receipt = %q, want first line followed by %q", stdout, details)
	}
}

func TestEmptyMachineAndCloudAccountListNotes(t *testing.T) {
	run := noteSession(t, service.Home(filepath.Join(t.TempDir(), "home")))
	const emptyJSON = "{\n  \"items\": [],\n  \"next_cursor\": null,\n  \"total\": 0\n}\n"
	for _, tc := range []struct {
		group string
		note  string
		tsv   string
	}{
		{
			"machine",
			"note: no machines yet; the first Filesystem added creates this one\n  to name it first: varve machine edit --slug SLUG\n",
			"slug\tfilesystem_count\tdescription\tid\ttags\n",
		},
		{
			"cloud-account",
			"note: no cloud accounts\n  to add one: varve cloud-account add NAME --provider PROVIDER\n",
			"slug\tname\tprovider\tprovider_account_id\tbucket_count\tid\taws.profile\tdescription\ttags\n",
		},
	} {
		for _, format := range []string{"table", "wide", "tsv", "json"} {
			wantStdout, wantStderr := "", tc.note
			switch format {
			case "tsv":
				wantStdout, wantStderr = tc.tsv, ""
			case "json":
				wantStdout, wantStderr = emptyJSON, ""
			}

			stdout, stderr, exit := run(tc.group, "list", "-o", format)
			if exit != 0 || stdout != wantStdout || stderr != wantStderr {
				t.Errorf("%s list -o %s: exit %d, stdout %q, stderr %q; want exit 0, stdout %q, stderr %q",
					tc.group, format, exit, stdout, stderr, wantStdout, wantStderr)
			}
		}
	}
}
