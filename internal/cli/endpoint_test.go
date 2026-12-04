// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/testtemp"
)

// TestSocketEndpointPath checks that Unix endpoints preserve POSIX paths.
func TestSocketEndpointPath(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, path string
	}{
		{"POSIX", "unix:///tmp/api/v1", "/tmp/api/v1"},
		{"POSIX drive-like name", "unix:///D:/api/v1", "/D:/api/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := url.Parse(tc.endpoint)
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Scheme != "unix" || parsed.Host != "" || parsed.Path != tc.path {
				t.Errorf("scheme %q, host %q, path %q; want unix, empty host and path %q",
					parsed.Scheme, parsed.Host, parsed.Path, tc.path)
			}
		})
	}
}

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
	original := http.DefaultTransport
	transport := original.(*http.Transport).Clone()
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == namedAddr {
			address = addr.String()
		}
		return dial(ctx, network, address)
	}
	http.DefaultTransport = transport
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		http.DefaultTransport = original
	})

	runCommand(t, []string{"show", "--endpoint", "http://" + namedAddr, "--allow-http-host", host, "work:atlas"})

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
	if exit != exitFailure || !strings.Contains(stderr, "307") {
		t.Errorf("exit = %d, stderr %q; want %d and the redirect named", exit, stderr, exitFailure)
	}
}

func TestEndpointScopesInheritedToken(t *testing.T) {
	var authorization atomic.Value
	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(endpoint.Close)
	original := http.DefaultTransport
	http.DefaultTransport = endpoint.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = original })

	t.Setenv("VARVE_TOKEN_FILE", "")
	t.Setenv("VARVE_TOKEN", "local-server-token")

	for _, endpointVar := range []string{"http://127.0.0.1:9090", ""} {
		t.Setenv("VARVE_ENDPOINT", endpointVar)
		runCommand(t, []string{"show", "--endpoint", endpoint.URL, "work:atlas"})
		if got := authorization.Load(); got != "" {
			t.Errorf("Authorization for HTTPS with VARVE_ENDPOINT=%q = %q, want an unauthenticated request", endpointVar, got)
		}
	}

	t.Setenv("VARVE_ENDPOINT", endpoint.URL)
	runCommand(t, []string{"show", "work:atlas"})
	if got := authorization.Load(); got != "Bearer local-server-token" {
		t.Errorf("Authorization for a token paired with the HTTPS endpoint = %q", got)
	}

	authorization.Store("")
	_, stderr, exit := runCommand(t, []string{"show", "--token-file", "", "work:atlas"})
	wantStderr := "error: --token-file needs FILE, got \"\"\n  see: varve show --help\n"
	if got := authorization.Load(); exit != exitUsage || got != "" || stderr != wantStderr {
		t.Errorf("--token-file \"\": exit %d, Authorization %q, stderr %q; want %d, no request and stderr %q", exit, got, stderr, exitUsage, wantStderr)
	}

	file := filepath.Join(t.TempDir(), "https-token")
	if err := os.WriteFile(file, []byte("https-server-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VARVE_ENDPOINT", "http://127.0.0.1:9090")
	runCommand(t, []string{"show", "--endpoint", endpoint.URL, "--token-file", file, "work:atlas"})
	if got := authorization.Load(); got != "Bearer https-server-token" {
		t.Errorf("Authorization for the explicitly selected token file = %q", got)
	}
}

// TestEndpointKeepsInheritedTokenOnThisMachine checks that, with
// VARVE_ENDPOINT not set, an inherited VARVE_TOKEN goes to a plain http://
// endpoint at a loopback address, allowed or not, and not to an allowed
// host elsewhere, unless VARVE_ENDPOINT names that host.
func TestEndpointKeepsInheritedTokenOnThisMachine(t *testing.T) {
	var requests atomic.Int32
	var authorization atomic.Value
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		authorization.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(endpoint.Close)

	const host = "example.invalid"
	addr := endpoint.Listener.Addr().(*net.TCPAddr)
	remote := "http://" + net.JoinHostPort(host, strconv.Itoa(addr.Port))
	original := http.DefaultTransport
	transport := original.(*http.Transport).Clone()
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == strings.TrimPrefix(remote, "http://") {
			address = addr.String()
		}
		return dial(ctx, network, address)
	}
	http.DefaultTransport = transport
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		http.DefaultTransport = original
	})

	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_TOKEN_FILE", "")
	t.Setenv("VARVE_TOKEN", "local-server-token")

	runCommand(t, []string{"show", "--endpoint", remote, "--allow-http-host", host, "work:atlas"})
	if got := authorization.Load(); requests.Load() != 1 || got != "" {
		t.Errorf("requests = %d, Authorization for an allowed host with VARVE_ENDPOINT unset = %q; want 1 and none", requests.Load(), got)
	}

	runCommand(t, []string{"show", "--endpoint", endpoint.URL, "work:atlas"})
	if got := authorization.Load(); requests.Load() != 2 || got != "Bearer local-server-token" {
		t.Errorf("requests = %d, Authorization for a loopback endpoint with VARVE_ENDPOINT unset = %q; want 2 and Bearer local-server-token", requests.Load(), got)
	}

	t.Setenv("VARVE_ALLOW_HTTP_HOSTS", addr.IP.String())
	runCommand(t, []string{"show", "--endpoint", endpoint.URL, "work:atlas"})
	if got := authorization.Load(); requests.Load() != 3 || got != "Bearer local-server-token" {
		t.Errorf("requests = %d, Authorization for an allowed loopback endpoint with VARVE_ENDPOINT unset = %q; want 3 and Bearer local-server-token", requests.Load(), got)
	}
	t.Setenv("VARVE_ALLOW_HTTP_HOSTS", "")

	t.Setenv("VARVE_ENDPOINT", remote)
	runCommand(t, []string{"show", "--endpoint", remote, "--allow-http-host", host, "work:atlas"})
	if got := authorization.Load(); requests.Load() != 4 || got != "Bearer local-server-token" {
		t.Errorf("requests = %d, Authorization for the allowed host VARVE_ENDPOINT names = %q; want 4 and Bearer local-server-token", requests.Load(), got)
	}
}

func TestEndpointSendsTokenFileWithUppercaseScheme(t *testing.T) {
	var authorization atomic.Value
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(endpoint.Close)

	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("endpoint-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VARVE_ENDPOINT", "HTTP"+strings.TrimPrefix(endpoint.URL, "http"))
	t.Setenv("VARVE_TOKEN_FILE", file)
	runCommand(t, []string{"show", "work:atlas"})
	if got := authorization.Load(); got != "Bearer endpoint-token" {
		t.Errorf("Authorization for uppercase VARVE_ENDPOINT = %q, want Bearer endpoint-token", got)
	}
}

func TestEndpointRedactsEchoedToken(t *testing.T) {
	const token = "secret-endpoint-token"
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		echo := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		fmt.Fprintf(w, `{"error":{"code":"INVALID_REQUEST","message":"echo: %[1]s","details":{"%[1]s":[{"nested":"%[1]s"}]},"request_id":"%[1]s"}}`, echo)
	}))
	t.Cleanup(endpoint.Close)
	t.Setenv("VARVE_ENDPOINT", endpoint.URL)
	t.Setenv("VARVE_TOKEN_FILE", "")
	t.Setenv("VARVE_TOKEN", token)

	_, stderr, exit := runCommand(t, []string{"show", "work:atlas"})
	if exit == 0 || strings.Contains(stderr, token) || !strings.Contains(stderr, "echo: [redacted]") {
		t.Errorf("exit = %d, stderr = %q, want a redacted error", exit, stderr)
	}

	_, stderr, exit = runCommand(t, []string{"show", "work:atlas", "-o", "json"})
	const want = `{"error":{"code":"INVALID_REQUEST","message":"echo: [redacted]","details":{"[redacted]":[{"nested":"[redacted]"}]},"request_id":"[redacted]"}}`
	if exit != exitFailure || !sameJSON(t, stderr, want) {
		t.Errorf("exit = %d, stderr = %q, want a redacted JSON error", exit, stderr)
	}
}

// TestEndpointNamesSuccessStatusByCode reports an answer that is no API
// answer by its status code, never by the reason phrase that repeats the
// token and a query.
func TestEndpointNamesSuccessStatusByCode(t *testing.T) {
	const token = "success-status-token"
	stderr := runAgainstHijacked(t, token, func(w *bufio.ReadWriter, echo string) {
		fmt.Fprintf(w, "HTTP/1.1 200 /?signature=private-query %s\r\nContent-Type: text/plain\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok", echo)
	})
	if strings.Contains(stderr, token) || strings.Contains(stderr, "private-query") || !strings.Contains(stderr, "200 OK") {
		t.Errorf("stderr = %q, want the status as 200 OK without the token or the query", stderr)
	}
}

// TestEndpointNamesNoQueryOnFailedRead reports a successful answer whose
// malformed trailer repeats the token and a query without either.
func TestEndpointNamesNoQueryOnFailedRead(t *testing.T) {
	const token = "trailer-token"
	stderr := runAgainstHijacked(t, token, func(w *bufio.ReadWriter, echo string) {
		fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n2\r\n{}\r\n0\r\n/?signature=private-query %s\r\n\r\n", echo)
	})
	if strings.Contains(stderr, token) || strings.Contains(stderr, "private-query") || !strings.Contains(stderr, "200 OK") {
		t.Errorf("stderr = %q, want a failed read naming 200 OK without the token or the query", stderr)
	}
}

// runAgainstHijacked runs show against an endpoint that writes its raw
// answer with answer, given the bearer token the request sent, and
// returns what the command wrote to stderr after it failed.
func runAgainstHijacked(t *testing.T, token string, answer func(*bufio.ReadWriter, string)) string {
	t.Helper()
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connection, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()

		answer(buffered, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if err := buffered.Flush(); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(endpoint.Close)
	t.Setenv("VARVE_ENDPOINT", endpoint.URL)
	t.Setenv("VARVE_TOKEN_FILE", "")
	t.Setenv("VARVE_TOKEN", token)

	_, stderr, exit := runCommand(t, []string{"show", "work:atlas"})
	if exit == 0 {
		t.Errorf("exit = 0, stderr = %q, want a failure", stderr)
	}
	return stderr
}

func TestEndpointRefusesSecretsInURL(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
		want string
		env  bool
	}{
		{"userinfo flag", "https://private-user:private-password@localhost", "https://[redacted]@localhost", false},
		{"query env", "https://localhost?token=private-query", "https://localhost[redacted]", true},
		{"malformed userinfo", "https://private-user:private-%zz@localhost", "https://[redacted]@localhost", false},
		{"empty query", "https://localhost?", "https://localhost[redacted]", false},
		{"fragment", "https://localhost/path#private-fragment", "https://localhost/path[redacted]", false},
		{"missing scheme", "localhost:7410", "localhost:7410", false},
		{"schemeless userinfo", "//private-user:private-password@localhost", "//[redacted]@localhost", false},
		{"missing host", "https://", "https://", false},
		{"unix with a host", "unix://tmp/varve.sock", "unix://tmp/varve.sock", false},
		{"unix without a path", "unix:", "unix:", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"show", "work:atlas"}
			if tc.env {
				t.Setenv("VARVE_ENDPOINT", tc.url)
			} else {
				args = append(args, "--endpoint", tc.url)
			}
			_, stderr, exit := runCommand(t, args)
			want := fmt.Sprintf("error: --endpoint needs URL, got %q", tc.want)
			if first, _, _ := strings.Cut(stderr, "\n"); exit != exitUsage || first != want {
				t.Errorf("exit = %d, first stderr line = %q, want %q", exit, first, want)
			}
		})
	}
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

	check := func(t *testing.T, file string) {
		t.Helper()
		_, stderr, exit := runCommand(t, []string{"show", "work:atlas", "--endpoint", endpoint.URL, "--token-file", file})
		if exit == 0 || requests.Swap(0) != 0 || !strings.Contains(stderr, "cannot be read") {
			t.Errorf("exit = %d, stderr = %q, want an unreadable token error before dialing", exit, stderr)
		}
	}
	t.Run("oversized", func(t *testing.T) { check(t, large) })
	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(dir, "link")
		testtemp.Symlink(t, regular, link)
		check(t, link)
	})
}

func TestEndpointErrorRedaction(t *testing.T) {
	path := filepath.ToSlash(filepath.Join(t.TempDir(), "absent@local.sock"))
	socket := "unix:///" + strings.TrimPrefix(strings.ReplaceAll(path, ":", "%3A"), "/")
	for _, tc := range []struct {
		name, endpoint, secret, sentence string
	}{
		{"missing scheme", "user:pass@localhost:7410", "pass", `--endpoint needs URL, got "[redacted]"`},
		{"slash in password", "https://u:pa/ss@h", "pa/ss", `--endpoint needs URL, got "https://[redacted]@h"`},
		{"query in password", "https://u:pa?ss@h", "u:pa", `--endpoint needs URL, got "[redacted]"`},
		{"opaque unix", "unix:user:pass@x", "pass", `--endpoint needs URL, got "[redacted]"`},
		{"plain http", "http://example.test/u:pass@h", "pass", `--endpoint needs URL, got "http://[redacted]@h"`},
		{"ordinary socket", socket, "user:pass", "the server at " + socket + " cannot be reached"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "ordinary socket" {
				skipUnixEndpoint(t)
			}
			t.Setenv("VARVE_ENDPOINT", tc.endpoint)
			_, stderr, exit := runCommand(t, []string{"show", "work:atlas"})
			if exit == 0 || strings.Contains(stderr, tc.secret) || !strings.Contains(stderr, tc.sentence) {
				t.Errorf("exit = %d, stderr = %q, want %q without %q", exit, stderr, tc.sentence, tc.secret)
			}
		})
	}
}

func TestMalformedHTTPEndpointRedaction(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, secret, sentence string
		args                             []string
	}{
		{"slash in user", "https://SE/CRET@h", "SE/CRET", `--endpoint needs URL, got "https://[redacted]@h"`, []string{"show", "work:atlas"}},
		{"numeric port", "https://u:123/SECRET@h", "SECRET", `--endpoint needs URL, got "https://[redacted]@h"`, []string{"-v", "show", "work:atlas"}},
		{"empty port", "http://localhost:/SECRET@h", "SECRET", `--endpoint needs URL, got "http://[redacted]@h"`, []string{"-v", "show", "work:atlas"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VARVE_ENDPOINT", tc.endpoint)
			stdout, stderr, exit := runCommand(t, tc.args)
			if exit != exitUsage || strings.Contains(stdout, tc.secret) || strings.Contains(stderr, tc.secret) || !strings.Contains(stderr, tc.sentence) {
				t.Errorf("exit = %d, stdout = %q, stderr = %q; want exit 2 and %q without %q", exit, stdout, stderr, tc.sentence, tc.secret)
			}
		})
	}
}

// TestEndpointUnavailableAnswer checks that an UNAVAILABLE a server answered
// prints the server's message through --endpoint, and that the command
// line's own sentence is kept for an endpoint that gave no answer.
func TestEndpointUnavailableAnswer(t *testing.T) {
	t.Setenv("VARVE_TOKEN", "")
	t.Setenv("VARVE_TOKEN_FILE", "")

	const message = "the record cannot be written: the disk is full"
	answering := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintf(w, `{"error": {"code": "UNAVAILABLE", "message": %q, "details": {}}}`, message)
	}))
	t.Cleanup(answering.Close)

	refused := httptest.NewServer(http.NotFoundHandler())
	refused.Close()

	for _, tc := range []struct {
		name, endpoint, want string
		json                 bool
	}{
		{"answered", answering.URL, "error: " + message + "\n", false},
		{"answered json", answering.URL, `{"error": {"code": "UNAVAILABLE", "message": "` + message + `", "details": {}, "request_id": null}}`, true},
		{"refused", refused.URL, "error: the server at " + refused.URL + " cannot be reached\n", false},
		{"refused json", refused.URL, `{"error": {"code": "UNAVAILABLE", "message": "the server at ` + refused.URL + ` cannot be reached", "details": {}, "request_id": null}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"show", "work:atlas", "--endpoint", tc.endpoint}
			if tc.json {
				args = append(args, "-o", "json")
			}
			_, stderr, exit := runCommand(t, args)

			matches := stderr == tc.want
			if tc.json {
				matches = sameJSON(t, stderr, tc.want)
			}
			if exit != exitFailure || !matches {
				t.Errorf("exit = %d, stderr = %q; want exit 1 and %q", exit, stderr, tc.want)
			}
		})
	}
}

func skipUnixEndpoint(t *testing.T) {
	t.Helper()
	if storagepath.NativeWindows {
		t.Skip("Windows uses named pipe endpoints")
	}
}
