// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const readOnlyRecord = `{"server":{"features":[],"read_only":true,"default_bucket_reader":"server","drop_offs":[]}}`

// TestStorageCheckOfAClientsBucket checks a Bucket the client reads: the
// command asks the provider itself, for a recorded Bucket and for an address
// the server refuses, and asks nothing where the server would refuse.
func TestStorageCheckOfAClientsBucket(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	asked := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<Error><Code>AccessDenied</Code></Error>`)
	}))
	defer provider.Close()

	stored := func(uri, live string) standInAnswer {
		return ok(`{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"near","kind":"bucket","reader":"client","protocol":"s3","live_listing":` + live +
			`,"uri":"` + uri + `","anonymous":false,"options":{"region":"us-east-1","path_style":true,"endpoint_url":"` + provider.URL + `"}}`)
	}
	note := "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n  endpoint: " + provider.URL + "\n"
	for _, test := range []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string
		asks   bool
		want   commandRun
	}{
		{
			"recorded", map[string][]standInAnswer{"GET /api/v1/storage/near": {stored("s3://near", "true")}}, []string{"near"}, true,
			commandRun{stdout: "near cannot be read: access was denied or this command found no credentials for it\n", stderr: note, exit: 1},
		},
		{
			"an address", map[string][]standInAnswer{"POST /api/v1/storage-check": {refusal(400, "INVALID_REQUEST", `{"field": "uri", "reason": "client_reader"}`)}},
			[]string{"s3://near", "--endpoint-url", provider.URL}, true,
			commandRun{stdout: "s3://near cannot be read: access was denied or this command found no credentials for it\n", stderr: note, exit: 1},
		},
		{
			"live listing off", map[string][]standInAnswer{"GET /api/v1/storage/near": {stored("s3://near", "false")}}, []string{"near"}, false,
			commandRun{exit: 1},
		},
		{
			"read-only server", map[string][]standInAnswer{"GET /api/v1/storage/near": {stored("s3://near", "true")}, "GET /api/v1/record": {ok(readOnlyRecord)}}, []string{"near"}, false,
			commandRun{exit: 1},
		},
		{
			"server that does not say it is read-only", map[string][]standInAnswer{"GET /api/v1/storage/near": {stored("s3://near", "true")}, "GET /api/v1/record": {refusal(503, "UNAVAILABLE", `{}`)}}, []string{"near"}, false,
			commandRun{exit: 1},
		},
		{
			"directory bucket at an address", map[string][]standInAnswer{"POST /api/v1/storage-check": {ok(`{"reachable":false,"reason":"not_listable","suggested_options":{}}`)}},
			[]string{"s3://logs--use1-az4--x-s3", "--endpoint-url", provider.URL}, false,
			commandRun{stdout: "s3://logs--use1-az4--x-s3 cannot be read: varve does not list a Bucket of this kind\n", exit: 1},
		},
		{
			"directory bucket", map[string][]standInAnswer{"GET /api/v1/storage/near": {stored("s3://logs--use1-az4--x-s3", "true")}}, []string{"near"}, false,
			commandRun{stdout: "near cannot be read: varve does not list a Bucket of this kind\n", exit: 1},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			asked = 0
			if test.routes["GET /api/v1/record"] == nil {
				test.routes["GET /api/v1/record"] = []standInAnswer{ok(strings.Replace(readOnlyRecord, "true", "false", 1))}
			}
			server, _ := serveRoutes(t, test.routes)
			run := runAgainst(t, server, append([]string{"storage", "check"}, test.args...)...)
			if asked > 0 != test.asks {
				t.Errorf("asked the provider %d times, want asking %t", asked, test.asks)
			}
			if test.want.stdout == "" {
				if run.exit != test.want.exit || run.stdout != "" || run.stderr == "" {
					t.Errorf("run = %+v, want a refusal", run)
				}
				return
			}
			run.check(t, test.want)
		})
	}
}

// TestStorageCheckMistakes refuses a flag the operand does not take, also one
// turned off, and names a refused option by its flag.
func TestStorageCheckMistakes(t *testing.T) {
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage-check": {{http.StatusBadRequest, `{"error": {"code": "INVALID_REQUEST", "message": "\"options.endpoint_url\" is not an endpoint", "details": {"field": "options.endpoint_url"}, "request_id": null}}`}},
	})
	for _, args := range [][]string{
		{"gs://logs", "--s3-fips=false"},
		{"archive", "--anonymous=false"},
		{"s3://logs/2026"},
	} {
		if run := runAgainst(t, server, append([]string{"storage", "check"}, args...)...); run.exit != exitUsage {
			t.Errorf("%v = %+v, want a mistake of the command line", args, run)
		}
	}
	signed := runAgainst(t, server, "storage", "check", "https://example.com/x?sig=test", "--anonymous=false")
	if signed.exit != exitUsage || !strings.Contains(signed.stderr, "Remove the signature query") {
		t.Errorf("run = %+v, want the signature refused first", signed)
	}
	sameWrites(t, stand)

	run := runAgainst(t, server, "storage", "check", "s3://logs", "--endpoint-url", "nowhere")
	run.check(t, commandRun{stderr: "error: --endpoint-url is not an endpoint\n", exit: 1})
}

// TestStorageCheckAliasExpansionAndDiscovery checks that storage check expands
// offline aliases (t3://, b2:// --s3-region) and resolves reader-side aliases
// (r2:// via CLOUDFLARE_ACCOUNT_ID) before sending canonical requests.
func TestStorageCheckAliasExpansionAndDiscovery(t *testing.T) {
	const accountID = "0123456789abcdef0123456789abcdef"
	const r2Endpoint = "https://" + accountID + ".r2.cloudflarestorage.com"
	const reachable = `{"reachable":true,"suggested_options":{}}`

	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
		sent string
	}{
		{
			name: "t3 offline",
			args: []string{"t3://logs"},
			sent: `POST /api/v1/storage-check {"options":{"endpoint_url":"https://t3.storage.dev","path_style":false,"region":"auto"},"uri":"s3://logs"}`,
		},
		{
			name: "b2 offline with region",
			args: []string{"b2://logs", "--s3-region", "us-east-005"},
			sent: `POST /api/v1/storage-check {"options":{"endpoint_url":"https://s3.us-east-005.backblazeb2.com","region":"us-east-005"},"uri":"s3://logs"}`,
		},
		{
			name: "r2 reader discovery via CLOUDFLARE_ACCOUNT_ID",
			env:  map[string]string{"CLOUDFLARE_ACCOUNT_ID": accountID},
			args: []string{"r2://logs"},
			sent: `POST /api/v1/storage-check {"options":{"endpoint_url":"` + r2Endpoint + `","region":"auto"},"uri":"s3://logs"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLOUDFLARE_ACCOUNT_ID", "")
			t.Setenv("AWS_CONFIG_FILE", t.TempDir()+"/empty-config")
			t.Setenv("AWS_ENDPOINT_URL", "")
			t.Setenv("AWS_ENDPOINT_URL_S3", "")
			t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "")
			t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			server, stand := serveRoutes(t, map[string][]standInAnswer{"POST /api/v1/storage-check": {ok(reachable)}})
			got := runAgainst(t, server, append([]string{"storage", "check"}, tc.args...)...)
			if got.exit != 0 || got.stdout != "s3://logs can be read\n" {
				t.Fatalf("exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
			}
			sameWrites(t, stand, tc.sent)
		})
	}
}
