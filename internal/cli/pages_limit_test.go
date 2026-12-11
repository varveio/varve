// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
)

// TestAllHasNoLimitOverTheWalk checks that each list read with --all
// sends every request with no deadline, so a walk of many pages is not cut
// off by the time limit of a command that reads one page: the in-process
// server refuses any request that carries a deadline.
func TestAllHasNoLimitOverTheWalk(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")

	for _, args := range [][]string{
		{"find", "--all"},
		{"tag", "--list", "--all"},
		{"storage", "list", "--all"},
		{"machine", "list", "--all"},
		{"inventory", "list", "--all"},
		{"cloud-account", "list", "--all"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			second := false
			connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
				client, err := apiclient.Local(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					if deadline, ok := r.Context().Deadline(); ok {
						w.WriteHeader(http.StatusInternalServerError)
						_, _ = io.WriteString(w, `{"error": {"code": "INTERNAL", "message": "`+r.URL.Path+` has a deadline at `+deadline.Format(time.RFC3339)+`", "details": {}, "request_id": null}}`)
						return
					}
					if r.URL.Query().Get("cursor") == "c2" || strings.Contains(readBody(r), `"c2"`) {
						second = true
						_, _ = io.WriteString(w, `{"items": [], "next_cursor": null}`)
						return
					}
					_, _ = io.WriteString(w, `{"items": [], "next_cursor": "c2"}`)
				}))
				return client, noRelease, err
			}

			var stdout, stderr bytes.Buffer
			root := New(connect, connect, &stdout, &stderr, BuildInfo{}, Runners{})
			if exit := Run(t.Context(), root, args); exit != 0 {
				t.Fatalf("exit %d: %s", exit, stderr.String())
			}
			if !second {
				t.Fatal("the second page was not asked for")
			}
		})
	}
}

// readBody is the body of r, read whole.
func readBody(r *http.Request) string {
	body, _ := io.ReadAll(r.Body)
	return string(body)
}

// TestDeadlineIsCanceled checks that a call the command's own time limit
// ended is reported as CANCELED, as the server reports a deadline it
// sees, and not as INTERNAL.
func TestDeadlineIsCanceled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the server was asked although the deadline had passed")
	}))
	defer server.Close()
	client, err := apiclient.Remote(server.URL+"/api/v1", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	_, callErr := client.ListStorageWithResponse(ctx, &apiv1.ListStorageParams{})
	if callErr == nil {
		t.Fatal("the call past its deadline did not fail")
	}

	for format, want := range map[outputFormat]string{
		formatTable: "error: canceled\n",
		formatJSON:  "{\n  \"error\": {\n    \"code\": \"CANCELED\",\n    \"details\": {},\n    \"message\": \"the request was canceled\",\n    \"request_id\": null\n  }\n}\n",
	} {
		var stderr bytes.Buffer
		root := New(nil, nil, io.Discard, &stderr, BuildInfo{}, Runners{})
		s := &session{app: &app{format: format}, command: root, client: client}
		if err := s.report(ctx, callErr); err != errReported {
			t.Fatalf("report returned %v", err)
		}
		if stderr.String() != want {
			t.Errorf("%v: standard error is %q, not %q", format, stderr.String(), want)
		}
	}
}
