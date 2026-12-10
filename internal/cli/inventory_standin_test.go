// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// Answers of the stand-in server shared by the tests of machine refresh
// and the inventory commands.
const (
	standInMachine     = `{"id": "mch_d6jc2rofctc5g3p2m7f0", "slug": "devbox"}`
	standInWork        = `{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem", "inventory_retention": "two", "settings": {"path": "/mnt/work"}}`
	standInArchive     = `{"id": "bk_d6jc2u0fctc5g3p2m7hg", "slug": "archive", "kind": "bucket"}`
	standInInventoryID = "inv_d6jf8q0fctc5g3p2m7k0"
	standInRunning     = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "ownership": "managed", "status": "running", "in_use": false, "progress": null, "result": null, "error": null, "use_error": null}`
	standInNotUsed     = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "ownership": "managed", "status": "completed", "in_use": false, "result": {"coverage": "truncated", "file_count": 310, "size_bytes": 4096}, "error": null, "use_error": {"code": "INVENTORY_NOT_USABLE", "message": "another inventory was put in use first", "details": {}, "request_id": null}}`
)

// standInRoutes is a stand-in server that answers each "METHOD /path" of
// its routes with a status and a body, every other request with 404
// NOT_FOUND, and keeps each request it was sent.
type standInRoutes struct {
	mu   sync.Mutex
	sent []sentRequest
}

// sentRequest is one request the stand-in server was sent.
type sentRequest struct {
	route string
	query string
	body  string
}

// standInAnswer is the status and the body of one route.
type standInAnswer struct {
	status int
	body   string
}

func ok(body string) standInAnswer {
	return standInAnswer{http.StatusOK, body}
}

func refusal(status int, code, details string) standInAnswer {
	return standInAnswer{status, `{"error": {"code": "` + code + `", "message": "the server's own words", "details": ` + details + `, "request_id": null}}`}
}

// serveRoutes starts the stand-in server; a later answer of a route
// listed twice is given from its second call on, so a getInventory can
// move from running to an end.
func serveRoutes(t *testing.T, routes map[string][]standInAnswer) (*httptest.Server, *standInRoutes) {
	t.Helper()
	stand := &standInRoutes{}
	calls := map[string]int{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asPathsQuery(t, r)
		body, _ := io.ReadAll(r.Body)
		route := r.Method + " " + r.URL.Path

		stand.mu.Lock()
		stand.sent = append(stand.sent, sentRequest{route: route, query: r.URL.RawQuery, body: string(body)})
		answers := routes[route]
		answer := refusal(http.StatusNotFound, "NOT_FOUND", `{}`)
		if len(answers) > 0 {
			answer = answers[min(calls[route], len(answers)-1)]
			calls[route]++
		}
		stand.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(answer.status)
		_, _ = io.WriteString(w, answer.body)
	}))
	t.Cleanup(server.Close)

	return server, stand
}

// asPathsQuery turns r, when it is a queryPathsGet, into the queryPaths
// it asks: its parameters read by the generated binding, as a server reads
// them, into the body. A stand-in then answers and records the two forms
// alike.
func asPathsQuery(t *testing.T, r *http.Request) {
	t.Helper()
	if r.Method != http.MethodGet || r.URL.Path != "/api/v1/paths" {
		return
	}
	capture := &pathsGetCapture{}
	wrapper := apiv1.ServerInterfaceWrapper{Handler: capture, ErrorHandlerFunc: func(_ http.ResponseWriter, _ *http.Request, err error) {
		t.Errorf("GET /api/v1/paths?%s: %v", r.URL.RawQuery, err)
	}}
	wrapper.QueryPathsGet(httptest.NewRecorder(), r)
	if !capture.bound {
		return // refused above: the stand-in answers the GET as no route
	}
	body, err := json.Marshal(capture.params.Body())
	if err != nil {
		t.Error(err)
		return
	}
	r.Method, r.URL.Path, r.URL.RawQuery = http.MethodPost, "/api/v1/paths/query", ""
	r.Body = io.NopCloser(bytes.NewReader(body))
}

// pathsGetCapture keeps the parameters of the one queryPathsGet it takes.
type pathsGetCapture struct {
	apiv1.ServerInterface
	params apiv1.QueryPathsGetParams
	bound  bool
}

func (capture *pathsGetCapture) QueryPathsGet(_ http.ResponseWriter, _ *http.Request, params apiv1.QueryPathsGetParams) {
	capture.params, capture.bound = params, true
}

// writes are the requests sent that are not a GET, as "METHOD /path?query
// body", in the order they were sent.
func (s *standInRoutes) writes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	var writes []string
	for _, request := range s.sent {
		if strings.HasPrefix(request.route, "GET ") {
			continue
		}
		line := request.route
		if request.query != "" {
			line += "?" + request.query
		}
		if request.body != "" {
			line += " " + request.body
		}
		writes = append(writes, line)
	}

	return writes
}

// queries are the query strings sent to route, in order.
func (s *standInRoutes) queries(route string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	var queries []string
	for _, request := range s.sent {
		if request.route == route {
			queries = append(queries, request.query)
		}
	}

	return queries
}

// commandRun is what one run of the command line printed and its exit.
type commandRun struct {
	stdout, stderr string
	exit           int
}

// runAgainst runs the command line against server, named by
// VARVE_ENDPOINT for this one run: a step it prints is then as typed
// without --endpoint, which the shell that ran it still has.
func runAgainst(t *testing.T, server *httptest.Server, args ...string) commandRun {
	t.Helper()
	previous, had := os.LookupEnv("VARVE_ENDPOINT")
	t.Setenv("VARVE_ENDPOINT", server.URL)
	stdout, stderr, exit := runCommand(t, args)
	if had {
		t.Setenv("VARVE_ENDPOINT", previous)
	} else {
		_ = os.Unsetenv("VARVE_ENDPOINT")
	}

	return commandRun{stdout, stderr, exit}
}

// check reports each stream and the exit that differ from want.
func (got commandRun) check(t *testing.T, want commandRun) {
	t.Helper()
	if got.exit != want.exit {
		t.Errorf("exit = %d, want %d", got.exit, want.exit)
	}
	if got.stdout != want.stdout {
		t.Errorf("stdout = %q, want %q", got.stdout, want.stdout)
	}
	if got.stderr != want.stderr {
		t.Errorf("stderr = %q, want %q", got.stderr, want.stderr)
	}
}

// sameWrites reports when the writes sent differ from want.
func sameWrites(t *testing.T, stand *standInRoutes, want ...string) {
	t.Helper()
	got := stand.writes()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sent %q, want %q", got, want)
	}
}

// withInventoryAge substitutes the age printed on this invocation into a
// full expected table while still requiring the source line's age syntax.
func withInventoryAge(want, got string) string {
	match := inventoryAgeInTable.FindStringSubmatch(got)
	if match != nil {
		return strings.Replace(want, "@AGE@", match[1], 1)
	}
	return want
}

var inventoryAgeInTable = regexp.MustCompile(`\AInventory as of [^\n]+ UTC · ([0-9]+[smhd] ago)(?: \(some rows are newer\))?\n`)
