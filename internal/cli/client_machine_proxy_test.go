// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// requestLog is what a proxied server was asked: one "METHOD /path" line a
// request, in order. queries has each with its query after "?".
type requestLog struct {
	mu      sync.Mutex
	lines   []string
	queries []string
}

func (log *requestLog) add(line string) {
	log.mu.Lock()
	defer log.mu.Unlock()
	log.lines = append(log.lines, line)
}

// take returns the lines logged and starts the log again.
func (log *requestLog) take() []string {
	log.mu.Lock()
	defer log.mu.Unlock()
	lines := log.lines
	log.lines = nil
	return lines
}

// count is how many lines logged begin with prefix.
func (log *requestLog) count(prefix string) int {
	log.mu.Lock()
	defer log.mu.Unlock()
	found := 0
	for _, line := range log.lines {
		if strings.HasPrefix(line, prefix) {
			found++
		}
	}
	return found
}

// asked is how many requests were route, "METHOD /path".
func (log *requestLog) asked(route string) int {
	log.mu.Lock()
	defer log.mu.Unlock()
	found := 0
	for _, line := range log.lines {
		if line == route {
			found++
		}
	}
	return found
}

// proxyHook answers a request in place of the server, or passes it on with
// forward.
type proxyHook func(w http.ResponseWriter, r *http.Request, forward http.Handler)

// before is a hook that sees each request, and may change it, before it is
// passed on.
func before(see func(*http.Request)) proxyHook {
	return func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		see(r)
		forward.ServeHTTP(w, r)
	}
}

// proxied is a server in front of target that logs each request and lets hook
// answer it. A nil hook passes every request on.
func proxied(t *testing.T, target *httptest.Server, hook proxyHook) (*httptest.Server, *requestLog) {
	t.Helper()
	address, err := url.Parse(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(address)
	log := &requestLog{}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r.Method + " " + r.URL.Path)
		log.mu.Lock()
		log.queries = append(log.queries, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		log.mu.Unlock()
		if hook == nil {
			forward.ServeHTTP(w, r)
			return
		}
		hook(w, r, forward)
	}))
	t.Cleanup(front.Close)
	return front, log
}

// forwardEdited passes r on and writes the answer with its body edited.
func forwardEdited(w http.ResponseWriter, r *http.Request, forward http.Handler, edit func([]byte) []byte) {
	recorded := httptest.NewRecorder()
	forward.ServeHTTP(recorded, r)
	body := edit(recorded.Body.Bytes())
	for key, values := range recorded.Header() {
		if key == "Content-Length" {
			continue
		}
		w.Header()[key] = values
	}
	w.WriteHeader(recorded.Code)
	_, _ = w.Write(body)
}

// requestBody reads r's body and puts it back for the server. A body that
// cannot be read is empty.
func requestBody(r *http.Request) []byte {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body
}

// failOnce answers the first request for path with UNAVAILABLE, and passes
// every other request on.
func failOnce(path string) proxyHook {
	var failed atomic.Bool
	return func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.URL.Path == path && failed.CompareAndSwap(false, true) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error": {"code": "UNAVAILABLE", "message": "try again", "details": {}, "request_id": null}}`))
			return
		}
		forward.ServeHTTP(w, r)
	}
}

// sendJSON sends body to the server as another client does, and returns an
// answer that is not a success as its error. It takes no testing.T: it may run
// in a handler's goroutine, which must not end the test.
func sendJSON(server *httptest.Server, method, path, body string) error {
	request, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if method == http.MethodPatch {
		request.Header.Set("Content-Type", "application/merge-patch+json")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	answer, _ := io.ReadAll(response.Body)
	if response.StatusCode >= 300 {
		return fmt.Errorf("%s %s = %d %s", method, path, response.StatusCode, answer)
	}
	return nil
}

// beforeFirst runs do once, before the first request of method to path is
// passed on.
func beforeFirst(method, path string, do func()) proxyHook {
	var done atomic.Bool
	return func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method == method && r.URL.Path == path && done.CompareAndSwap(false, true) {
			do()
		}
		forward.ServeHTTP(w, r)
	}
}

// afterBegin runs do once, after the server planned a path refresh and before
// the client has the plan. began reports whether it ran.
func afterBegin(do func()) (hook proxyHook, began *atomic.Bool) {
	began = &atomic.Bool{}
	return func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/path/refresh/begin") || began.Load() {
			forward.ServeHTTP(w, r)
			return
		}
		recorded := httptest.NewRecorder()
		forward.ServeHTTP(recorded, r)
		if recorded.Code == http.StatusOK && began.CompareAndSwap(false, true) {
			do()
		}
		for name, values := range recorded.Header() {
			w.Header()[name] = values
		}
		w.WriteHeader(recorded.Code)
		_, _ = w.Write(recorded.Body.Bytes())
	}, began
}

// completed reports whether a line of log completes a path refresh.
func completed(log []string) bool {
	for _, line := range log {
		if strings.Contains(line, "/path/refresh/complete") {
			return true
		}
	}
	return false
}
