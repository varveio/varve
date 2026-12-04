// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func TestScopedStatusReadsCountsInOneRoundTrip(t *testing.T) {
	// Port of TestOrientCommandComposition. The record view replaces the
	// individual count reads, and the command still returns all three totals.
	server, requests := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record": {ok(`{"home_path":"/record","server":{"features":[]},"status":{"counts":{"filesystem_count":11,"bucket_count":4,"registered_path_count":20}}}`)},
	})
	run := runAgainst(t, server, "status", "--include", "conventions", "-o", "json")
	var record apiv1.Record
	if err := json.Unmarshal([]byte(run.stdout), &record); err != nil {
		t.Fatal(err)
	}
	if run.exit != 0 || record.Status == nil || record.Status.Counts.FilesystemCount != 11 ||
		record.Status.Counts.BucketCount != 4 || record.Status.Counts.RegisteredPathCount != 20 {
		t.Fatalf("status = %+v", run)
	}
	queries := requests.queries("GET /api/v1/record")
	requests.mu.Lock()
	requestCount := len(requests.sent)
	requests.mu.Unlock()
	if requestCount != 1 || len(queries) != 1 {
		t.Fatalf("sent %d requests, record queries %v, want one status view read", requestCount, queries)
	}
	query, err := url.ParseQuery(queries[0])
	if err != nil || query.Get("view") != "status" || query.Get("location") == "" {
		t.Fatalf("record query = %q, want view=status and caller location", queries[0])
	}
}

func TestStatusShowsSanitizedConnection(t *testing.T) {
	// Port of TestOrientRejectedEndpointRedactsLocation for the status error
	// envelope and exit semantics, followed by the accepted connection.
	endpoint := "https://user:s3cret@record.example/base?token=query-secret#fragment-secret"
	for _, mode := range []string{"json", "table"} {
		stdout, stderr, exit := runCommand(t, []string{"--endpoint", endpoint, "status", "-o", mode})
		if exit == 0 || stdout != "" || !strings.Contains(stderr, "record.example/base") {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", mode, exit, stdout, stderr)
		}
		for _, secret := range []string{"user", "s3cret", "query-secret", "fragment-secret"} {
			if strings.Contains(stderr, secret) {
				t.Fatalf("%s: diagnostic disclosed %q", mode, secret)
			}
		}
	}

	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record": {ok(`{"home_path":"/record","server":{"features":[]},"status":{"here":{"state":"unavailable"},"counts":{"filesystem_count":11,"bucket_count":4,"registered_path_count":20}}}`)},
	})
	local := runAgainst(t, server, "status", "--include", "conventions")
	var fields []string
	for _, line := range strings.Split(local.stdout, "\n") {
		if strings.HasPrefix(line, "Record:") || strings.HasPrefix(line, "Record contains ") {
			fields = append(fields, strings.Join(strings.Fields(line), " "))
		}
	}
	want := []string{"Record: /record at " + server.URL, "Record contains 11 Filesystems, 4 Buckets, 20 registered paths"}
	if local.exit != 0 || !reflect.DeepEqual(fields, want) {
		t.Fatalf("status = %+v, want %q", local, want)
	}
}

// TestScopedStatusShowsPlacementExamples ports the renderer assertions for
// applied scope, effective filters, escaped examples and truncated samples.
func TestScopedStatusShowsPlacementExamples(t *testing.T) {
	const answer = `{
		"own_machine": {"slug": "workstation"},
		"home_path": "/record",
		"server": {"features": []},
		"status": {
			"conventions": {
				"scope": "nearest",
				"under": null,
				"tags": {"kind":["report"], "project":["a","b"]},
				"items": [{
					"target": {"storage_id": "fs_ck000000041061050o3g", "path": "reports\n\u001b"},
					"description": "a\tline\n\u001b",
					"reason": "nearest",
					"tag_values": {"kind":"report"},
					"description_truncated": true,
					"tags_truncated": false
				}],
				"more": true
			}
		}
	}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record": {ok(answer)},
	})
	run := runAgainst(t, server, "status", "--tag", "project=a", "--tag", "project=b", "--tag", "kind=report")
	if run.exit != 0 || run.stderr != "" {
		t.Fatalf("status = %+v", run)
	}
	normalized := strings.Join(strings.Fields(run.stdout), " ")
	for _, want := range []string{
		"Scope: nearest",
		"Tags: kind=report, project=a, project=b",
		`fs_ck000000041061050o3g:reports\u{A}\u{1B} (nearest) a\u{9}line\u{A}\u{1B}`,
	} {
		if !strings.Contains(normalized, want) {
			t.Errorf("status output is missing %q: %s", want, run.stdout)
		}
	}
	wantEnding := `fs_ck000000041061050o3g:reports\u{A}\u{1B} (nearest) a\u{9}line\u{A}\u{1B}` + "\nmore suitable examples not shown\n"
	if !strings.HasSuffix(run.stdout, wantEnding) || strings.Contains(run.stdout, "\nno suitable example shown\n") {
		t.Errorf("truncated sample must end with %q and no empty-sample footer: %q", wantEnding, run.stdout)
	}
}

func TestStatusDistinguishesFailedAndEmptySections(t *testing.T) {
	const plain = `{"home_path":"/record","own_machine":null,"status":{"here":{"state":"unavailable"}}}`
	const failed = `{"home_path":"/record","own_machine":null,"status":{"here":{"state":"unavailable"},"conventions_error":{"code":"INTERNAL","message":"store is busy"}}}`
	const empty = `{"home_path":"/record","own_machine":null,"status":{"here":{"state":"unavailable"},"conventions":{"scope":"none","tags":{},"items":[],"more":false}}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record": {ok(plain), ok(failed), ok(empty), ok(failed)},
	})

	baseline := runAgainst(t, server, "status")
	if baseline.exit != 0 || baseline.stderr != "" || !strings.Contains(baseline.stdout, "Record contains 0 Filesystems, 0 Buckets, 0 registered paths\n") {
		t.Fatalf("plain status = %+v", baseline)
	}
	runAgainst(t, server, "status", "--include", "conventions").check(t, commandRun{
		stdout: baseline.stdout,
		stderr: "warning: the examples could not be read: store is busy\n",
	})
	withEmpty := runAgainst(t, server, "status", "--include", "conventions")
	if withEmpty.exit != 0 || withEmpty.stderr != "" || !strings.Contains(withEmpty.stdout, "no suitable example shown\n") {
		t.Fatalf("status with empty examples = %+v", withEmpty)
	}
	asJSON := runAgainst(t, server, "status", "--include", "conventions", "-o", "json")
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(asJSON.stdout)); err != nil || compact.String() != failed ||
		asJSON.stderr != "" || asJSON.exit != 0 {
		t.Fatalf("JSON status with failed examples = %+v: %v", asJSON, err)
	}
}
