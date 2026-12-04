// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// localhostEndpoint replaces the localhost lookup with addresses and
// guards dials (guardDials).
func localhostEndpoint(t *testing.T, allow string, addresses ...netip.Addr) func() []string {
	t.Helper()
	stubLocalhost(t, func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "localhost" {
			t.Errorf("lookup of %q, want localhost", host)
		}
		return addresses, nil
	})

	return guardDials(t, allow)
}

// stubLocalhost replaces the localhost lookup for the test.
func stubLocalhost(t *testing.T, lookup func(context.Context, string, string) ([]netip.Addr, error)) {
	t.Helper()
	original := lookupLocalhost
	lookupLocalhost = lookup
	t.Cleanup(func() {
		lookupLocalhost = original
	})
}

// guardDials replaces the default transport's dial with one that records
// each address dialled and connects only to allow, the numeric address of
// a listener the test opened; every other dial fails, so no test reaches
// a name or another machine. It returns the recorded addresses.
func guardDials(t *testing.T, allow string) func() []string {
	t.Helper()
	var mutex sync.Mutex
	var dialled []string
	originalTransport := http.DefaultTransport
	transport := originalTransport.(*http.Transport).Clone()
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		mutex.Lock()
		dialled = append(dialled, address)
		mutex.Unlock()
		if address != allow {
			return nil, errors.New("test refuses to dial " + address)
		}
		return dial(ctx, network, address)
	}
	http.DefaultTransport = transport

	t.Cleanup(func() {
		transport.CloseIdleConnections()
		http.DefaultTransport = originalTransport
	})

	return func() []string {
		mutex.Lock()
		defer mutex.Unlock()
		return append([]string(nil), dialled...)
	}
}

// TestPlainHTTPLocalhostDialsOnlyVerifiedLoopback checks that a plain-HTTP
// localhost endpoint is admitted only when every address localhost
// resolves to is loopback, and that the client then dials those numeric
// addresses rather than the name.
func TestPlainHTTPLocalhostDialsOnlyVerifiedLoopback(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_TOKEN_FILE", "")
	t.Setenv("VARVE_TOKEN", "local-server-token")
	t.Setenv("VARVE_ALLOW_HTTP_HOSTS", "")

	for _, address := range []string{"127.0.0.1", "::1"} {
		t.Run("admits "+address, func(t *testing.T) {
			listener, err := net.Listen("tcp", net.JoinHostPort(address, "0"))
			if err != nil {
				t.Skipf("no %s listener: %v", address, err)
			}
			var authorization atomic.Value
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				authorization.Store(r.Header.Get("Authorization"))
				w.WriteHeader(http.StatusNotFound)
			}))
			server.Listener.Close()
			server.Listener = listener
			server.Start()
			t.Cleanup(server.Close)

			port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
			want := net.JoinHostPort(address, port)
			dialled := localhostEndpoint(t, want, netip.MustParseAddr(address))
			runCommand(t, []string{"show", "--endpoint", "http://localhost:" + port, "work:atlas"})

			if got := dialled(); len(got) != 1 || got[0] != want {
				t.Errorf("dialled %q, want only %q", got, want)
			}
			if got, _ := authorization.Load().(string); got != "Bearer local-server-token" {
				t.Errorf("Authorization = %q, want the token", got)
			}
		})
	}

	for _, test := range []struct {
		name      string
		addresses []netip.Addr
	}{
		{"off machine", []netip.Addr{netip.MustParseAddr("192.0.2.1")}},
		{"partly off machine", []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("2001:db8::1")}},
		{"no address", nil},
	} {
		t.Run("refuses "+test.name, func(t *testing.T) {
			dialled := localhostEndpoint(t, "", test.addresses...)
			_, stderr, exit := runCommand(t, []string{"show", "--endpoint", "http://localhost:7410", "work:atlas"})

			if got := dialled(); len(got) != 0 {
				t.Errorf("dialled %q, want no dial", got)
			}
			if exit != exitUsage || !strings.Contains(stderr, "http://localhost:7410 is plain http to another machine; --allow-http-host HOST allows it") {
				t.Errorf("exit = %d, stderr %q; want %d and the remote-HTTP mistake", exit, stderr, exitUsage)
			}
		})
	}
}

// TestPlainHTTPLocalhostLookupEndsWithTheCommand checks that the localhost
// lookup runs under the command's deadline, so a stalled resolver cannot
// hold the command past it.
func TestPlainHTTPLocalhostLookupEndsWithTheCommand(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_TOKEN_FILE", "")
	t.Setenv("VARVE_TOKEN", "local-server-token")
	t.Setenv("VARVE_ALLOW_HTTP_HOSTS", "")

	looking := make(chan context.Context, 1)
	stubLocalhost(t, func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		looking <- ctx
		<-ctx.Done()
		return nil, ctx.Err()
	})
	dialled := guardDials(t, "")

	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	exited := make(chan int, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})
		exited <- Run(parent, root, []string{"show", "--endpoint", "http://localhost:7410", "work:atlas"})
	}()

	lookup := <-looking
	deadline, ok := lookup.Deadline()
	if !ok || time.Until(deadline) > readLimit {
		t.Errorf("lookup deadline %v (set %v), want within the command's %v", deadline, ok, readLimit)
	}

	// Ending the parent ends the held lookup either way, so the test does
	// not wait out the deadline itself.
	cancel()
	if exit := <-exited; exit == 0 {
		t.Errorf("exit = %d after the lookup ended, want a failure", exit)
	}
	if got := dialled(); len(got) != 0 {
		t.Errorf("dialled %q, want no dial", got)
	}
}
