// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestEndpointUserAgent checks that every request to an http or a socket
// endpoint, a retried one included, carries one User-Agent naming varve
// and its version.
func TestEndpointUserAgent(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_TOKEN", "")
	t.Setenv("VARVE_TOKEN_FILE", "")

	const want = "varve/1.2.3"
	build := BuildInfo{Version: "v1.2.3", Commit: "abc1234"}

	t.Run("http", func(t *testing.T) {
		server := httptest.NewServer(recordUserAgents(t, want))
		t.Cleanup(server.Close)
		runWithBuild(t, build, "show", "--endpoint", server.URL, "work:atlas")
	})

	t.Run("socket", func(t *testing.T) {
		skipUnixEndpoint(t)
		socket := filepath.Join(testtemp.SocketDirectory(t), "varve.sock")
		listener, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: recordUserAgents(t, want)}
		go func() { _ = server.Serve(listener) }()
		t.Cleanup(func() { _ = server.Close() })
		runWithBuild(t, build, "show", "--endpoint", "unix://"+socket, "work:atlas")
	})
}

// recordUserAgents answers the first request 429, to be retried, and every
// later one 404. When the test ends it checks that the request after the
// 429 repeated it and that each request carried want as its one
// User-Agent.
func recordUserAgents(t *testing.T, want string) http.Handler {
	t.Helper()
	var mu sync.Mutex
	var requests []string
	var agents [][]string
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		if len(requests) < 2 || requests[1] != requests[0] {
			t.Errorf("requests = %q, want the first one retried", requests)
		}
		for i, got := range agents {
			if !slices.Equal(got, []string{want}) {
				t.Errorf("request %d (%s) User-Agent = %q, want [%q]", i, requests[i], got, want)
			}
		}
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		first := len(requests) == 0
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		agents = append(agents, r.Header.Values("User-Agent"))
		mu.Unlock()

		if first {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
}

func runWithBuild(t *testing.T, build BuildInfo, args ...string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := New(nil, nil, &stdout, &stderr, build, Runners{})
	Run(context.Background(), root, args)
}

func TestUserAgentValue(t *testing.T) {
	for _, tc := range []struct{ version, want string }{
		{"v0.2.0", "varve/0.2.0"},
		{"0.2.0-dev", "varve/0.2.0-dev"},
		{"v0.0.0-20261201000000-0123456789ab", "varve/0.0.0-20261201000000-0123456789ab"},
		{"v2.0.0+incompatible", "varve/2.0.0+incompatible"},
		{"", "varve/" + developmentVersion},
		{"v", "varve/" + developmentVersion},
		{"1.0 beta", "varve/" + developmentVersion},
		{"1.0/2", "varve/" + developmentVersion},
		{"1.0\r\nX-Injected: 1", "varve/" + developmentVersion},
		{"1.0\xff", "varve/" + developmentVersion},
		{"1.0é", "varve/" + developmentVersion},
	} {
		if got := userAgent(tc.version); got != tc.want {
			t.Errorf("userAgent(%q) = %q, want %q", tc.version, got, tc.want)
		}
	}
}

// TestUserAgentLeavesRequest checks that the request the caller passed
// keeps its headers.
func TestUserAgentLeavesRequest(t *testing.T) {
	var sent http.Header
	transport := identified{
		next: roundTripper(func(r *http.Request) (*http.Response, error) {
			sent = r.Header
			return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Request: r}, nil
		}),
		userAgent: "varve/1.2.3",
	}

	request := httptest.NewRequest(http.MethodGet, "http://example.org/api/v1/record", nil)
	request.Header.Set("User-Agent", "caller/1")
	request.Header.Set("Accept", "application/json")
	if _, err := transport.RoundTrip(request); err != nil {
		t.Fatal(err)
	}

	if got := request.Header.Values("User-Agent"); !slices.Equal(got, []string{"caller/1"}) {
		t.Errorf("caller's User-Agent = %q, want [caller/1]", got)
	}
	if got := sent.Values("User-Agent"); !slices.Equal(got, []string{"varve/1.2.3"}) {
		t.Errorf("sent User-Agent = %q, want [varve/1.2.3]", got)
	}
	if got := sent.Get("Accept"); got != "application/json" {
		t.Errorf("sent Accept = %q, want application/json", got)
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
