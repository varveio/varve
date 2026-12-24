// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"testing"
)

// TestRefusedMemberNamedAsFlag checks the text of a refusal the server
// gives for one member: it names the flag that gave the member, whether
// the server quoted the member or not, and keeps the server's message
// where the member's name is a plain word in it. The JSON error is the
// server's as it sent it. The refusals are the record's own.
func TestRefusedMemberNamedAsFlag(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		route   string
		refusal string
		stderr  string
	}{
		{
			"a quoted member",
			[]string{"inventory", "import", "media", "/data/listings/media", "--expected-digest", "bad"},
			"POST /api/v1/storage/media/inventories/import",
			`{"error": {"code": "INVALID_REQUEST", "details": {"field": "expected_manifest_digest"}, "message": "\"expected_manifest_digest\" is not sha256: and 64 lowercase hexadecimal digits", "request_id": null}}`,
			"error: --expected-digest is not sha256: and 64 lowercase hexadecimal digits\n",
		},
		{
			"a member the server leaves unquoted",
			[]string{"cloud-account", "add", "Lab AWS", "--provider", "aws", "--account-id", "1234"},
			"POST /api/v1/cloud-accounts",
			`{"error": {"code": "INVALID_REQUEST", "details": {"field": "provider_account_id"}, "message": "provider_account_id is not this provider's: an AWS account ID is 12 digits", "request_id": null}}`,
			"error: --account-id is not this provider's: an AWS account ID is 12 digits\n",
		},
		{
			"a member's name as a plain word",
			[]string{"storage", "add", "s3://example-public", "--s3-region", "us-east-1", "--anonymous"},
			"POST /api/v1/storage",
			`{"error": {"code": "INVALID_REQUEST", "message": "anonymous access is disabled", "details": {"field": "anonymous"}, "request_id": null}}`,
			"error: anonymous access is disabled\n",
		},
		{
			"the entry limit of a refresh of a root",
			[]string{"refresh", "archive:", "--max-entries", "5"},
			"POST " + tsvPathBase + "/path/refresh",
			`{"error": {"code": "INVALID_REQUEST", "details": {"field": "max_entry_count"}, "message": "\"max_entry_count\" is not taken for the root", "request_id": null}}`,
			"error: --max-entries is not taken for the root\n",
		},
		{
			"the time limit of a refresh of a root",
			[]string{"refresh", "archive:", "--max-duration", "5s"},
			"POST " + tsvPathBase + "/path/refresh",
			`{"error": {"code": "INVALID_REQUEST", "details": {"field": "max_duration_seconds"}, "message": "\"max_duration_seconds\" is not taken for the root", "request_id": null}}`,
			"error: --max-duration is not taken for the root\n",
		},
		{
			"a full read asked of a refresh of a root",
			[]string{"refresh", "archive:", "--require-full"},
			"POST " + tsvPathBase + "/path/refresh",
			`{"error": {"code": "INVALID_REQUEST", "details": {"field": "require_full"}, "message": "\"require_full\" is not taken for the root", "request_id": null}}`,
			"error: --require-full is not taken for the root\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive": {ok(standInArchive)},
				tc.route:                      {{http.StatusBadRequest, tc.refusal}},
			})
			runAgainst(t, server, tc.args...).check(t, commandRun{stderr: tc.stderr, exit: exitFailure})

			got := runAgainst(t, server, append(tc.args, "-o", "json")...)
			if got.exit != exitFailure || got.stdout != "" || !sameJSON(t, got.stderr, tc.refusal) {
				t.Errorf("-o json: exit %d, stdout %q, stderr %s; want exit %d and the server's refusal", got.exit, got.stdout, got.stderr, exitFailure)
			}
		})
	}
}
