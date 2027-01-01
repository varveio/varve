// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/testtemp"
)

func TestEndpointBypassesEnvironmentProxy(t *testing.T) {
	// net/http caches the environment proxy settings on first use.
	const child = "VARVE_TEST_ENDPOINT_PROXY"
	if os.Getenv(child) != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestEndpointBypassesEnvironmentProxy$")
		cmd.Env = append(os.Environ(), child+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("endpoint proxy test: %v\n%s", err, output)
		}
		return
	}

	var proxyRequests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyRequests.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(proxy.Close)
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Setenv("REQUEST_METHOD", "")
	t.Setenv("VARVE_TOKEN", "")
	t.Setenv("VARVE_TOKEN_FILE", "")

	var endpointRequests atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		endpointRequests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(endpoint.Close)

	const host = "varve-endpoint.test"
	addr := endpoint.Listener.Addr().(*net.TCPAddr)
	namedAddr := net.JoinHostPort(host, strconv.Itoa(addr.Port))
	transport := http.DefaultTransport.(*http.Transport).Clone()
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == namedAddr {
			address = addr.String()
		}
		return dial(ctx, network, address)
	}
	t.Cleanup(transport.CloseIdleConnections)

	h := thisHost()
	h.transport = transport
	runConnectedOn(t, h, "", nil, nil, "show", "--endpoint", "http://"+namedAddr, "--allow-http-host", host, "work:atlas")

	if direct, proxied := endpointRequests.Load(), proxyRequests.Load(); direct != 1 || proxied != 0 {
		t.Errorf("requests to endpoint = %d, to proxy = %d; want 1 and 0", direct, proxied)
	}
}

// TestEndpointRefusesRedirect checks that the endpoint client follows no
// redirect, so the token never reaches the host a redirect names.
func TestEndpointRefusesRedirect(t *testing.T) {
	var reached atomic.Int32
	var authorization atomic.Value
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		authorization.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(elsewhere.Close)

	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	}))
	t.Cleanup(endpoint.Close)

	t.Setenv("VARVE_TOKEN", "secret-token")
	_, stderr, exit := runCommand(t, []string{"show", "--endpoint", endpoint.URL, "work:atlas"})

	if reached.Load() != 0 {
		t.Errorf("the redirect was followed: %d requests, Authorization %q", reached.Load(), authorization.Load())
	}
	want := "error: the server answered with a redirect, which is not followed: 307 Temporary Redirect\n" +
		"  this is a fault in varve; --verbose shows the request\n" +
		"  report it with varve version output at https://github.com/varveio/varve/issues\n"
	if exit != exitFailure || stderr != want {
		t.Errorf("exit = %d, stderr %q; want %d and %q", exit, stderr, exitFailure, want)
	}
}

// TestEndpointSendsTheTokenItIsMeantFor checks which token each request
// carries: an inherited VARVE_TOKEN goes to the endpoint VARVE_ENDPOINT
// names, and with VARVE_ENDPOINT unset to a plain http:// endpoint at a
// loopback address, allowed or not; never to an https:// endpoint or an
// allowed host elsewhere that VARVE_ENDPOINT does not name. A token file
// goes to the endpoint it is given with, and VARVE_TOKEN_FILE to the
// endpoint VARVE_ENDPOINT names in any letter case of its scheme.
func TestEndpointSendsTheTokenItIsMeantFor(t *testing.T) {
	type request struct{ server, authorization string }
	var mu sync.Mutex
	var sent []request
	answer := func(server string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			sent = append(sent, request{server, r.Header.Get("Authorization")})
			mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
		})
	}
	secure := httptest.NewTLSServer(answer("https"))
	t.Cleanup(secure.Close)
	plain := httptest.NewServer(answer("http"))
	t.Cleanup(plain.Close)

	// example.invalid stands for another machine: it dials the plain
	// server. The transport trusts the https server.
	const host = "example.invalid"
	addr := plain.Listener.Addr().(*net.TCPAddr)
	remote := net.JoinHostPort(host, strconv.Itoa(addr.Port))
	transport := secure.Client().Transport.(*http.Transport).Clone()
	var dialer net.Dialer
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == remote {
			address = addr.String()
		}
		return dialer.DialContext(ctx, network, address)
	}
	t.Cleanup(transport.CloseIdleConnections)
	h := thisHost()
	h.transport = transport

	dir := t.TempDir()
	httpsToken := filepath.Join(dir, "https-token")
	endpointToken := filepath.Join(dir, "endpoint-token")
	for file, token := range map[string]string{httpsToken: "https-server-token\n", endpointToken: "endpoint-token\n"} {
		if err := os.WriteFile(file, []byte(token), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	const inherited = "local-server-token"
	for _, tc := range []struct {
		name                         string
		endpoint, token, file, allow string // VARVE_ENDPOINT, VARVE_TOKEN, VARVE_TOKEN_FILE, VARVE_ALLOW_HTTP_HOSTS
		args                         []string
		want                         request
	}{
		{"https, VARVE_ENDPOINT another", "http://127.0.0.1:9090", inherited, "", "", []string{"--endpoint", secure.URL}, request{"https", ""}},
		{"https, VARVE_ENDPOINT unset", "", inherited, "", "", []string{"--endpoint", secure.URL}, request{"https", ""}},
		{"https VARVE_ENDPOINT names", secure.URL, inherited, "", "", nil, request{"https", "Bearer " + inherited}},
		{"https with its token file", "http://127.0.0.1:9090", inherited, "", "", []string{"--endpoint", secure.URL, "--token-file", httpsToken}, request{"https", "Bearer https-server-token"}},
		{"allowed host elsewhere, VARVE_ENDPOINT unset", "", inherited, "", "", []string{"--endpoint", "http://" + remote, "--allow-http-host", host}, request{"http", ""}},
		{"loopback, VARVE_ENDPOINT unset", "", inherited, "", "", []string{"--endpoint", plain.URL}, request{"http", "Bearer " + inherited}},
		{"allowed loopback, VARVE_ENDPOINT unset", "", inherited, "", addr.IP.String(), []string{"--endpoint", plain.URL}, request{"http", "Bearer " + inherited}},
		{"allowed host VARVE_ENDPOINT names", "http://" + remote, inherited, "", "", []string{"--endpoint", "http://" + remote, "--allow-http-host", host}, request{"http", "Bearer " + inherited}},
		{"VARVE_TOKEN_FILE, VARVE_ENDPOINT in capitals", "HTTP" + strings.TrimPrefix(plain.URL, "http"), "", endpointToken, "", nil, request{"http", "Bearer endpoint-token"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VARVE_ENDPOINT", tc.endpoint)
			t.Setenv("VARVE_TOKEN", tc.token)
			t.Setenv("VARVE_TOKEN_FILE", tc.file)
			t.Setenv("VARVE_ALLOW_HTTP_HOSTS", tc.allow)
			mu.Lock()
			sent = nil
			mu.Unlock()

			runConnectedOn(t, h, "", nil, nil, append([]string{"show", "work:atlas"}, tc.args...)...)

			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(sent, []request{tc.want}) {
				t.Errorf("sent %+v, want one request %+v", sent, tc.want)
			}
		})
	}
}

// TestEndpointRedactsTheTokenInAnswers runs show against an endpoint whose
// raw answer repeats the bearer token it was sent, and a query: the error
// printed holds neither, and an answer that is no API answer is named by
// its status code, never by the reason phrase that repeats them.
func TestEndpointRedactsTheTokenInAnswers(t *testing.T) {
	const token = "secret-endpoint-token"
	const fault = "  this is a fault in varve; --verbose shows the request\n" +
		"  report it with varve version output at https://github.com/varveio/varve/issues\n"
	const echoed = "HTTP/1.1 400 Bad Request\r\nContent-Type: application/json\r\nConnection: close\r\n\r\n" +
		`{"error":{"code":"INVALID_REQUEST","message":"echo: %[1]s","details":{"%[1]s":[{"nested":"%[1]s"}]},"request_id":"%[1]s"}}`
	for _, tc := range []struct {
		name   string
		answer string // %[1]s is the token sent
		args   []string
		want   string // an error object where it begins with {
	}{
		{"an error", echoed, nil, "error: echo: [redacted]\n"},
		{"an error as JSON", echoed, []string{"-o", "json"}, `{"error":{"code":"INVALID_REQUEST","message":"echo: [redacted]","details":{"[redacted]":[{"nested":"[redacted]"}]},"request_id":"[redacted]"}}`},
		{"a reason phrase", "HTTP/1.1 200 /?signature=private-query %[1]s\r\nContent-Type: text/plain\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok", nil, "error: unexpected answer from the server: 200 OK\n" + fault},
		{"a trailer", "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n2\r\n{}\r\n0\r\n/?signature=private-query %[1]s\r\n\r\n", nil, "error: read the server's answer: 200 OK\n" + fault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				connection, buffered, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer connection.Close()
				fmt.Fprintf(buffered, tc.answer, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
				if err := buffered.Flush(); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(endpoint.Close)
			t.Setenv("VARVE_ENDPOINT", endpoint.URL)
			t.Setenv("VARVE_TOKEN_FILE", "")
			t.Setenv("VARVE_TOKEN", token)

			stdout, stderr, exit := runCommand(t, append([]string{"show", "work:atlas"}, tc.args...))
			matches := stderr == tc.want
			if strings.HasPrefix(tc.want, "{") {
				matches = sameJSON(t, stderr, tc.want)
			}
			if exit != exitFailure || stdout != "" || !matches {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit 1 and %q", exit, stdout, stderr, tc.want)
			}
		})
	}
}

// TestEndpointRefusesAMalformedURL refuses an endpoint, given by
// --endpoint or VARVE_ENDPOINT, that is no URL Varve reaches or that
// carries a secret: a mistake of the command line that shows the URL with
// its user information, query and fragment redacted, and no part of it
// where a malformed one cannot be told apart.
func TestEndpointRefusesAMalformedURL(t *testing.T) {
	const record = "https://user:s3cret@record.example/base?token=query-secret#fragment-secret"
	for _, tc := range []struct {
		name     string
		endpoint string
		env      bool     // VARVE_ENDPOINT, not --endpoint
		args     []string // show work:atlas when nil
		shown    string
	}{
		{"user information", "https://private-user:private-password@localhost", false, nil, "https://[redacted]@localhost"},
		{"a query", "https://localhost?token=private-query", true, nil, "https://localhost[redacted]"},
		{"malformed user information", "https://private-user:private-%zz@localhost", false, nil, "https://[redacted]@localhost"},
		{"an empty query", "https://localhost?", false, nil, "https://localhost[redacted]"},
		{"a fragment", "https://localhost/path#private-fragment", false, nil, "https://localhost/path[redacted]"},
		{"no scheme", "localhost:7410", false, nil, "localhost:7410"},
		{"no scheme with user information", "//private-user:private-password@localhost", false, nil, "//[redacted]@localhost"},
		{"no host", "https://", false, nil, "https://"},
		{"unix with a host", "unix://tmp/varve.sock", false, nil, "unix://tmp/varve.sock"},
		{"unix without a path", "unix:", false, nil, "unix:"},
		{"no scheme before user information", "user:pass@localhost:7410", true, nil, "[redacted]"},
		{"a slash in the password", "https://u:pa/ss@h", true, nil, "https://[redacted]@h"},
		{"a question mark in the password", "https://u:pa?ss@h", true, nil, "[redacted]"},
		{"opaque unix with user information", "unix:user:pass@x", true, nil, "[redacted]"},
		{"plain http with user information in the path", "http://example.test/u:pass@h", true, nil, "http://[redacted]@h"},
		{"a slash in the user", "https://SE/CRET@h", true, nil, "https://[redacted]@h"},
		{"a numeric port before the path", "https://u:123/SECRET@h", true, []string{"-v", "show", "work:atlas"}, "https://[redacted]@h"},
		{"a password and no host", "https://u:SECRET", false, nil, "https://[redacted]"},
		{"an escaped @", "https://u:SECRET%40host", true, nil, "https://[redacted]"},
		{"a pair and no scheme", "KEY:SECRET", false, nil, "[redacted]"},
		{"a word for the port", "https://host:SECRET/x", false, nil, "https://[redacted]"},
		{"a word", "SECRET", true, nil, "[redacted]"},
		{"one slash", "https:/KEY:SECRET/x", false, nil, "https:/[redacted]"},
		{"a pair for a socket", "unix:KEY:SECRET", false, nil, "unix:[redacted]"},
		{"another scheme", "ftp://host/x", false, nil, "ftp://host/x"},
		{"a host and no scheme", "localhost", false, nil, "localhost"},
		{"a host's full name and no scheme", "varve.example.com/", false, nil, "varve.example.com/"},
		{"a host, a port and a path", "localhost:7410/base", false, nil, "localhost:7410/base"},
		{"the path of a socket", "/run/varve.sock", false, nil, "/run/varve.sock"},
		{"a pair in brackets", "[KEY:SECRET]:443", false, nil, "[redacted]"},
		{"an IPv6 address and no scheme", "[::1]:443", false, nil, "[::1]:443"},
		{"the token that serve makes", strings.Repeat("0a", 32), false, nil, "[redacted]"},
		{"an empty port", "http://localhost:/SECRET@h", true, []string{"-v", "show", "work:atlas"}, "http://[redacted]@h"},
		{"user information, query and fragment", record, false, []string{"status", "-o", "table"}, "https://[redacted]@record.example/base[redacted]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := tc.args
			if args == nil {
				args = []string{"show", "work:atlas"}
			}
			command := args[slices.IndexFunc(args, func(arg string) bool { return !strings.HasPrefix(arg, "-") })]
			t.Setenv("VARVE_ENDPOINT", "")
			if tc.env {
				t.Setenv("VARVE_ENDPOINT", tc.endpoint)
			} else {
				args = append([]string{"--endpoint", tc.endpoint}, args...)
			}

			stdout, stderr, exit := runCommand(t, args)
			want := fmt.Sprintf("error: --endpoint needs URL, got %q\n"+
				"  URL: http://HOST:PORT, https://HOST or https://HOST:PORT, unix:///PATH, or on Windows npipe:///NAME\n  see: varve %s --help\n", tc.shown, command)
			commandRun{stdout, stderr, exit}.check(t, commandRun{stderr: want, exit: exitUsage})
		})
	}

	t.Run("as JSON", func(t *testing.T) {
		t.Setenv("VARVE_ENDPOINT", "")
		stdout, stderr, exit := runCommand(t, []string{"--endpoint", record, "status", "-o", "json"})
		want := `{"error": {"code": "INVALID_REQUEST", "message": "--endpoint needs URL, got \"https://[redacted]@record.example/base[redacted]\"", "details": {}, "request_id": null}}`
		if exit != exitUsage || stdout != "" || !sameJSON(t, stderr, want) {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 2 and %s", exit, stdout, stderr, want)
		}
	})
}

func TestEndpointRejectsUnsafeTokenFile(t *testing.T) {
	var requests atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(endpoint.Close)
	dir := t.TempDir()
	regular := filepath.Join(dir, "token")
	if err := os.WriteFile(regular, []byte("endpoint-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(dir, "large-token")
	if err := os.WriteFile(large, []byte(strings.Repeat("x", 64<<10)), 0o600); err != nil {
		t.Fatal(err)
	}

	check := func(t *testing.T, file, reason string) {
		t.Helper()
		_, stderr, exit := runCommand(t, []string{"show", "work:atlas", "--endpoint", endpoint.URL, "--token-file", file})
		want := "error: the file of --token-file cannot be read: " + reason + "\n"
		if exit != exitFailure || requests.Swap(0) != 0 || stderr != want {
			t.Errorf("exit = %d, stderr = %q, want %q before dialing", exit, stderr, want)
		}
	}
	t.Run("oversized", func(t *testing.T) { check(t, large, "it does not hold a token") })
	t.Run("directory", func(t *testing.T) { check(t, dir, "it is a directory") })
	t.Run("permission", func(t *testing.T) {
		denied := filepath.Join(dir, "denied")
		if err := os.WriteFile(denied, []byte("endpoint-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		testtemp.Unreadable(t, denied)
		check(t, denied, "permission denied")
	})
	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(dir, "link")
		testtemp.Symlink(t, regular, link)
		check(t, link, "it is a symbolic link")
	})
}

// TestEndpointWithoutAnAnswer checks what a read prints, with exit 1, when
// its endpoint gives no answer of Varve: an UNAVAILABLE a server answered
// in the server's words; an endpoint that cannot be reached, its socket
// path printed whole, in the command line's own sentence; and an answer
// of something else, such as a load balancer, in a sentence a person can
// act on that never calls it a fault in varve.
func TestEndpointWithoutAnAnswer(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_TOKEN", "")
	t.Setenv("VARVE_TOKEN_FILE", "")

	const message = "the record cannot be written: the disk is full"
	answering := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintf(w, `{"error": {"code": "UNAVAILABLE", "message": %q, "details": {}}}`, message)
	}))
	t.Cleanup(answering.Close)

	// The dial refuses this address itself. The port of a server that was
	// closed is free for any other to take, and then something answers.
	const refusedAddr = "127.0.0.1:1"
	const refused = "http://" + refusedAddr
	transport := http.DefaultTransport.(*http.Transport).Clone()
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == refusedAddr {
			return nil, &net.OpError{Op: "dial", Net: network, Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
		}
		return dial(ctx, network, address)
	}
	t.Cleanup(transport.CloseIdleConnections)
	h := thisHost()
	h.transport = transport

	path := filepath.ToSlash(filepath.Join(t.TempDir(), "absent@local.sock"))
	socket := "unix:///" + strings.TrimPrefix(strings.ReplaceAll(path, ":", "%3A"), "/")

	foreign := func(status int) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("<html>load balancer</html>"))
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	missing, unavailable := foreign(http.StatusNotFound), foreign(http.StatusServiceUnavailable)

	for _, tc := range []struct {
		name, endpoint string
		json           bool
		want           string
	}{
		{"UNAVAILABLE", answering.URL, false, "error: " + message + "\n"},
		{"UNAVAILABLE as JSON", answering.URL, true, `{"error": {"code": "UNAVAILABLE", "message": "` + message + `", "details": {}, "request_id": null}}`},
		{"no server", refused, false, "error: the server at " + refused + " cannot be reached\n"},
		{"no server as JSON", refused, true, `{"error": {"code": "UNAVAILABLE", "message": "the server at ` + refused + ` cannot be reached", "details": {}, "request_id": null}}`},
		{"no socket", socket, false, "error: the server at " + socket + " cannot be reached\n"},
		{"not found by another server", missing, false, "error: no Varve server answered at " + missing + ": check the address (a server under a base path is addressed with it, e.g. https://host/path)\n"},
		{"unavailable from another server", unavailable, false, "error: the server is unavailable right now\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if strings.HasPrefix(tc.endpoint, "unix:") {
				skipUnixEndpoint(t)
			}
			args := []string{"show", "work:atlas", "--endpoint", tc.endpoint}
			if tc.json {
				args = append(args, "-o", "json")
			}
			got := runConnectedOn(t, h, "", nil, nil, args...)
			stdout, stderr, exit := got.stdout, got.stderr, got.exit

			matches := stderr == tc.want
			if tc.json {
				matches = sameJSON(t, stderr, tc.want)
			}
			if exit != exitFailure || stdout != "" || !matches {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit 1 and %q", exit, stdout, stderr, tc.want)
			}
		})
	}
}

// localhostEndpoint is thisHost with localhost at addresses, and guards
// dials (guardDials).
func localhostEndpoint(t *testing.T, allow string, addresses ...netip.Addr) (host, func() []string) {
	t.Helper()
	h := thisHost()
	h.lookupLocalhost = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "localhost" {
			t.Errorf("lookup of %q, want localhost", host)
		}
		return addresses, nil
	}
	var dialed func() []string
	h.transport, dialed = guardDials(t, allow)

	return h, dialed
}

// guardDials returns a transport whose dial records each address dialed and
// connects only to allow, the numeric address of a listener the test opened;
// every other dial fails, so no test reaches a name or another machine. It
// also returns the recorded addresses.
func guardDials(t *testing.T, allow string) (*http.Transport, func() []string) {
	t.Helper()
	var mutex sync.Mutex
	var dialed []string
	transport := http.DefaultTransport.(*http.Transport).Clone()
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		mutex.Lock()
		dialed = append(dialed, address)
		mutex.Unlock()
		if address != allow {
			return nil, errors.New("test refuses to dial " + address)
		}
		return dial(ctx, network, address)
	}
	t.Cleanup(transport.CloseIdleConnections)

	return transport, func() []string {
		mutex.Lock()
		defer mutex.Unlock()
		return append([]string(nil), dialed...)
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
			h, dialed := localhostEndpoint(t, want, netip.MustParseAddr(address))
			runConnectedOn(t, h, "", nil, nil, "show", "--endpoint", "http://localhost:"+port, "work:atlas")

			if got := dialed(); len(got) != 1 || got[0] != want {
				t.Errorf("dialed %q, want only %q", got, want)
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
			h, dialed := localhostEndpoint(t, "", test.addresses...)
			got := runConnectedOn(t, h, "", nil, nil, "show", "--endpoint", "http://localhost:7410", "work:atlas")

			if got := dialed(); len(got) != 0 {
				t.Errorf("dialed %q, want no dial", got)
			}
			if got.exit != exitUsage || !strings.Contains(got.stderr, "http://localhost:7410 is plain http to another machine; --allow-http-host HOST allows it") {
				t.Errorf("exit = %d, stderr %q; want %d and the remote-HTTP mistake", got.exit, got.stderr, exitUsage)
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
	h := thisHost()
	h.lookupLocalhost = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		looking <- ctx
		<-ctx.Done()
		return nil, ctx.Err()
	}
	var dialed func() []string
	h.transport, dialed = guardDials(t, "")

	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	exited := make(chan int, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		root := newRoot(h, nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})
		exited <- Run(parent, root, []string{"show", "--endpoint", "http://localhost:7410", "work:atlas"})
	}()

	var lookup context.Context
	select {
	case lookup = <-looking:
	case exit := <-exited:
		t.Fatalf("exit %d before the localhost lookup", exit)
	}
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
	if got := dialed(); len(got) != 0 {
		t.Errorf("dialed %q, want no dial", got)
	}
}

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

// TestVerboseTracesEachRequest checks that -v writes each request to
// standard error before what the command writes there, as the API path
// without the base path an endpoint is given with, and leaves standard
// output to the command: the JSON it prints, or nothing after a failure.
func TestVerboseTracesEachRequest(t *testing.T) {
	const basePath = "/private/review-capability"
	const trace = "verbose: GET /api/v1/inventories\n"
	const none = `{"items":[],"next_cursor":null,"total":0}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET " + basePath + "/api/v1/inventories": {ok(none)},
		"GET /api/v1/inventories":                 {refusal(http.StatusNotFound, "NOT_FOUND", "{}")},
	})
	endpoint := server.URL + basePath

	for _, tc := range []struct {
		name     string
		endpoint string
		format   string
		exit     int
		stdout   string // JSON where it is not empty
		stderr   string // after the trace; JSON where it begins with {
	}{
		{"JSON under a base path", endpoint, "json", 0, none, ""},
		{"table under a base path", endpoint, "table", 0, "", "note: no inventories\n" +
			"  to request one: varve --endpoint " + endpoint + " inventory create STORAGE\n" +
			"  to import one: varve --endpoint " + endpoint + " inventory import STORAGE LOCATION\n"},
		{"JSON of a failure", server.URL, "json", 1, "", refusal(http.StatusNotFound, "NOT_FOUND", "{}").body},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runAgainst(t, server, "--endpoint", tc.endpoint, "-v", "-o", tc.format, "inventory", "list")
			stderr, traced := strings.CutPrefix(got.stderr, trace)
			sameStdout := got.stdout == tc.stdout || (tc.stdout != "" && sameJSON(t, got.stdout, tc.stdout))
			sameStderr := stderr == tc.stderr || (strings.HasPrefix(tc.stderr, "{") && sameJSON(t, stderr, tc.stderr))
			if got.exit != tc.exit || !traced || !sameStdout || !sameStderr {
				t.Errorf("got %+v, want exit %d, stdout %q and stderr %q after %q", got, tc.exit, tc.stdout, tc.stderr, trace)
			}
		})
	}
}
