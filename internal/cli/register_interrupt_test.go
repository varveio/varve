// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// register interrupted after the server registered the path, as while it
// waits for the first measurement, says the path is registered, and how
// to see it, and ends as interrupted; where the path is not registered
// it says canceled alone, as before.
func TestRegisterInterruptedAfterTheWrite(t *testing.T) {
	for _, registered := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v1/storage/archive":
				_, _ = io.WriteString(w, standInArchive)
			case "POST /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/paths":
				// The write is committed; the interrupt comes as the first
				// measurement is made.
				// A server sees the client go once it has read the body.
				_, _ = io.Copy(io.Discard, r.Body)
				cancel()
				select {
				case <-r.Context().Done():
				case <-time.After(10 * time.Second):
					t.Error("the request was not canceled")
				}
			case "GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path":
				if !registered {
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, `{"error": {"code": "PATH_NOT_REGISTERED", "message": "new/ is not registered", "details": {"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "new/", "nearest_registered_path": ""}, "request_id": null}}`)
					return
				}
				_, _ = io.WriteString(w, `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "new/", "registered_at": "2026-11-24T03:10:00Z", "registration_method": "manual"}`)
			default:
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error": {"code": "NOT_FOUND", "message": "no route", "details": {}, "request_id": null}}`)
			}
		}))
		var stdout, stderr bytes.Buffer
		root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})
		exit := Run(ctx, root, []string{"register", "archive:new/", "--endpoint", server.URL})
		server.Close()
		want := ""
		if registered {
			want = "error: canceled; archive:new/ is registered\n  to see it: varve --endpoint " + server.URL + " show archive:new/\n"
		}
		if exit != exitInterrupted || stderr.String() != want || stdout.Len() != 0 {
			t.Errorf("registered %t: exit %d, stdout %q, stderr %q; want exit %d and stderr %q", registered, exit, stdout.String(), stderr.String(), exitInterrupted, want)
		}
	}
}

// register interrupted reads back the path it wrote, exactly: where
// runs/ is registered and the registration of runs was not committed,
// it says canceled alone, and never that runs/ is registered.
func TestRegisterInterruptedReadsTheExactPath(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/storage/archive":
			_, _ = io.WriteString(w, standInArchive)
		case "POST /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/paths":
			_, _ = io.Copy(io.Discard, r.Body)
			cancel()
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
				t.Error("the request was not canceled")
			}
		case "GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path":
			if r.URL.Query().Get("exact") != "true" {
				// Read without exact, runs is answered for runs/.
				_, _ = io.WriteString(w, `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "runs/", "registered_at": "2026-11-24T03:10:00Z"}`)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error": {"code": "PATH_NOT_REGISTERED", "message": "runs is not registered", "details": {"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "runs", "nearest_registered_path": ""}, "request_id": null}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error": {"code": "NOT_FOUND", "message": "no route", "details": {}, "request_id": null}}`)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})
	exit := Run(ctx, root, []string{"register", "archive:runs", "--exact", "--endpoint", server.URL})
	if exit != exitInterrupted || stderr.Len() != 0 || stdout.Len() != 0 {
		t.Errorf("exit %d, stdout %q, stderr %q; want exit %d and no output", exit, stdout.String(), stderr.String(), exitInterrupted)
	}
}
