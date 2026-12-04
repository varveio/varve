// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

// runWithStdin runs varve against server with stdin as standard input.
func runWithStdin(t *testing.T, server *httptest.Server, stdin string, args ...string) commandRun {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})
	root.SetIn(strings.NewReader(stdin))
	exit := Run(context.Background(), root, append(args, "--endpoint", server.URL))

	return commandRun{stdout.String(), stderr.String(), exit}
}

// TestRegisterFileMemberGivenTwice checks that a dry run names the duplicate
// JSON member, exits with a usage error, and sends no request.
func TestRegisterFileMemberGivenTwice(t *testing.T) {
	for _, tc := range []struct{ content, field string }{
		{`{"items":[{"path":"first","path":"last"}]}`, "items[0].path"},
		{`{"items":[{"path":"a"},{"path":"b","tags":{"team":"x","team":"y"}}]}`, "items[1].tags.team"},
		{`{"bogus":0,"items":[],"items":[]}`, "items"},
		{`{"items":[{"path":"a","path":"b","tags":{"t":"x","t":"y"}}]}`, "items[0].path"},
		{`{"items":[{"tags":{"t":"x","t":"y"},"path":"a","path":"b"}]}`, "items[0].tags.t"},
	} {
		server, stand := serveRoutes(t, nil)

		got := runWithStdin(t, server, tc.content, "register", "archive:", "-f", "-", "--dry-run", "-v")
		got.check(t, commandRun{
			stderr: "error: standard input: " + tc.field + " is given twice\n  see: varve register --help\n",
			exit:   exitUsage,
		})
		if len(stand.sent) != 0 {
			t.Errorf("%s: %d requests sent, want none", tc.content, len(stand.sent))
		}
	}
}

// TestRegisterFileMemberGivenTwiceJSON checks that the JSON error of a
// member given twice carries its field (api/v1/spec/cli/errors.md,
// *The command line's own mistakes*).
func TestRegisterFileMemberGivenTwiceJSON(t *testing.T) {
	server, stand := serveRoutes(t, nil)

	got := runWithStdin(t, server, `{"items":[{"path":"first","path":"last"}]}`,
		"register", "archive:", "-f", "-", "--dry-run", "-o", "json")
	if got.exit != exitUsage {
		t.Errorf("exit = %d, want %d", got.exit, exitUsage)
	}
	if !sameJSON(t, got.stderr, `{"error": {"code": "INVALID_REQUEST", "message": "standard input: items[0].path is given twice", "details": {"field": "items[0].path"}, "request_id": null}}`) {
		t.Errorf("stderr = %s", got.stderr)
	}
	if len(stand.sent) != 0 {
		t.Errorf("%d requests sent, want none", len(stand.sent))
	}
}

// TestRegisterFileEmptyNameGivenTwice checks that an empty member name
// given twice is reported with its empty field, which details.field
// carries present and empty.
func TestRegisterFileEmptyNameGivenTwice(t *testing.T) {
	server, stand := serveRoutes(t, nil)

	got := runWithStdin(t, server, `{"":0,"":1,"items":[]}`,
		"register", "archive:", "-f", "-", "--dry-run", "-o", "json")
	if got.exit != exitUsage {
		t.Errorf("exit = %d, want %d", got.exit, exitUsage)
	}
	if !sameJSON(t, got.stderr, `{"error": {"code": "INVALID_REQUEST", "message": "standard input:  is given twice", "details": {"field": ""}, "request_id": null}}`) {
		t.Errorf("stderr = %s", got.stderr)
	}
	if len(stand.sent) != 0 {
		t.Errorf("%d requests sent, want none", len(stand.sent))
	}
}

// TestRegisterFileUnderEmptyNameGivenTwice checks that a name given twice
// under a member with an empty name keeps that parent in its field.
func TestRegisterFileUnderEmptyNameGivenTwice(t *testing.T) {
	server, stand := serveRoutes(t, nil)

	got := runWithStdin(t, server, `{"":{"x":0,"x":1}}`, "register", "archive:", "-f", "-", "--dry-run", "-o", "json")
	if got.exit != exitUsage {
		t.Errorf("exit = %d, want %d", got.exit, exitUsage)
	}
	if !sameJSON(t, got.stderr, `{"error": {"code": "INVALID_REQUEST", "message": "standard input: .x is given twice", "details": {"field": ".x"}, "request_id": null}}`) {
		t.Errorf("stderr = %s", got.stderr)
	}
	if len(stand.sent) != 0 {
		t.Errorf("%d requests sent, want none", len(stand.sent))
	}
}
