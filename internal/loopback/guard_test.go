// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package loopback

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

const (
	refusedTarget = "request target is not permitted"
	refusedHost   = "request Host is not permitted"
	refusedOrigin = "request Origin is not permitted"
	refusedToken  = "a valid token is required"
)

// expectRefusal checks the status and contract error object from the TCP listener.
func expectRefusal(t *testing.T, label string, status int, body string, wantStatus int, wantMessage string) {
	t.Helper()
	if status != wantStatus {
		t.Errorf("%s: status %d, want %d", label, status, wantStatus)
	}

	var envelope struct {
		Error struct {
			Code      string         `json:"code"`
			Message   string         `json:"message"`
			Details   map[string]any `json:"details"`
			RequestID string         `json:"request_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil {
		t.Errorf("%s: expected one JSON error object: %v", label, err)
		return
	}

	wantCode := "FORBIDDEN"
	if wantStatus == http.StatusUnauthorized {
		wantCode = "UNAUTHORIZED"
	}
	failure := envelope.Error
	if failure.Code != wantCode || failure.Message != wantMessage || failure.Details == nil || failure.RequestID == "" {
		t.Errorf("%s: incomplete or unexpected error object %s", label, body)
	}
}

type guardedServer struct {
	listener *Listener
	token    string
	reached  atomic.Int32
	// sawAuthorization counts requests that reached the API with the header.
	sawAuthorization atomic.Int32
}

func startGuarded(t *testing.T, address string, authorities ...string) *guardedServer {
	t.Helper()
	config, err := NewConfig(context.Background(), address, authorities)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := config.Bind()
	familyMissing := errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT)
	if err != nil && strings.HasPrefix(address, "[") && familyMissing {
		t.Skipf("this host has no IPv6 loopback: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	listener, err := bound.Listen(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(listener.TokenPath())
	if err != nil {
		t.Fatal(err)
	}

	server := &guardedServer{listener: listener, token: strings.TrimSpace(string(content))}
	api := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		server.reached.Add(1)
		if request.Header.Get("Authorization") != "" {
			server.sawAuthorization.Add(1)
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(response, "{}\n")
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- listener.Serve(ctx, api) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	return server
}

func (server *guardedServer) send(t *testing.T, host string, header http.Header) (int, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, "http://"+server.listener.Address().String()+"/api/capabilities", nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		request.Host = host
	}
	for name, values := range header {
		request.Header[name] = values
	}
	response, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)

	return response.StatusCode, string(body)
}

// sendRaw writes one request as given and returns the status and body.
func (server *guardedServer) sendRaw(t *testing.T, requestText string) (int, string) {
	t.Helper()
	connection, err := net.Dial("tcp", server.listener.Address().String())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if _, err := io.WriteString(connection, requestText); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(connection), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)

	return response.StatusCode, string(body)
}

func (server *guardedServer) bearer() http.Header {
	return http.Header{"Authorization": {"Bearer " + server.token}}
}

func TestGuardRequiresTheToken(t *testing.T) {
	server := startGuarded(t, "127.0.0.1:0")

	refused := map[string]http.Header{
		"no header":     {},
		"wrong token":   {"Authorization": {"Bearer " + strings.Repeat("0", 64)}},
		"wrong scheme":  {"Authorization": {"Basic " + server.token}},
		"bare token":    {"Authorization": {server.token}},
		"two headers":   {"Authorization": {"Bearer " + server.token, "Bearer " + server.token}},
		"token suffix":  {"Authorization": {"Bearer " + server.token + "0"}},
		"empty bearer":  {"Authorization": {"Bearer "}},
		"cookie token":  {"Cookie": {"token=" + server.token}},
		"prefix of one": {"Authorization": {"Bearer " + server.token[:63]}},
	}
	for name, header := range refused {
		status, body := server.send(t, "", header)
		expectRefusal(t, name, status, body, http.StatusUnauthorized, refusedToken)
	}
	if server.reached.Load() != 0 {
		t.Fatalf("%d refused requests reached the API", server.reached.Load())
	}

	if status, _ := server.send(t, "", server.bearer()); status != http.StatusOK {
		t.Fatalf("the right token: status %d", status)
	}
	if status, _ := server.send(t, "", http.Header{"Authorization": {"bearer " + server.token}}); status != http.StatusOK {
		t.Fatalf("a lower-case scheme: status %d", status)
	}
	if server.sawAuthorization.Load() != 0 {
		t.Fatal("the API handler received the Authorization header")
	}
}

func TestGuardComparesThroughTheConstantTimePrimitive(t *testing.T) {
	server := startGuarded(t, "127.0.0.1:0")
	var candidates []string
	original := constantTimeCompare
	constantTimeCompare = func(candidate, secret []byte) int {
		candidates = append(candidates, string(candidate))
		return original(candidate, secret)
	}
	t.Cleanup(func() { constantTimeCompare = original })

	server.send(t, "", http.Header{"Authorization": {"Bearer wrong"}})
	server.send(t, "", server.bearer())
	if len(candidates) != 2 || candidates[0] != "wrong" || candidates[1] != server.token {
		t.Fatalf("constant-time comparisons = %d", len(candidates))
	}
}

func TestGuardRefusesOriginBeforeTheToken(t *testing.T) {
	server := startGuarded(t, "127.0.0.1:0")
	for _, origin := range []string{"null", "", "http://127.0.0.1:" + fmt.Sprint(server.listener.Address().Port()), "http://localhost:5173"} {
		for _, header := range []http.Header{{}, server.bearer()} {
			header = header.Clone()
			header["Origin"] = []string{origin}
			status, body := server.send(t, "", header)
			expectRefusal(t, fmt.Sprintf("Origin %q (token %t)", origin, header.Get("Authorization") != ""), status, body, http.StatusForbidden, refusedOrigin)
		}
	}
	if server.reached.Load() != 0 {
		t.Fatal("a request with Origin reached the API")
	}
}

func TestGuardAnswersOnlyForItsAuthorities(t *testing.T) {
	server := startGuarded(t, "127.0.0.1:0", "host.docker.internal", "alias.test:9999")
	port := server.listener.Address().Port()
	if port == 0 {
		t.Fatal("the bound port is still 0")
	}

	admitted := []string{
		fmt.Sprintf("127.0.0.1:%d", port),
		fmt.Sprintf("localhost:%d", port),
		fmt.Sprintf("LOCALHOST:%d", port),
		fmt.Sprintf("host.docker.internal:%d", port),
		"alias.test:9999",
	}
	for _, host := range admitted {
		if status, _ := server.send(t, host, server.bearer()); status != http.StatusOK {
			t.Errorf("Host %q: status %d, want 200", host, status)
		}
	}

	refused := []string{
		"127.0.0.1",
		"localhost",
		fmt.Sprintf("127.0.0.1:%d", port+1),
		fmt.Sprintf("evil.test:%d", port),
		fmt.Sprintf("[::1]:%d", port),
		fmt.Sprintf("alias.test:%d", port),
		fmt.Sprintf("host.docker.internal.evil.test:%d", port),
		fmt.Sprintf("[localhost]:%d", port),
		fmt.Sprintf("[127.0.0.1]:%d", port),
		fmt.Sprintf("[host.docker.internal]:%d", port),
	}
	for _, host := range refused {
		for _, header := range []http.Header{{}, server.bearer()} {
			status, body := server.send(t, host, header)
			expectRefusal(t, fmt.Sprintf("Host %q (token %t)", host, header.Get("Authorization") != ""), status, body, http.StatusForbidden, refusedHost)
		}
	}

	forwarded := server.bearer()
	forwarded["X-Forwarded-Host"] = []string{fmt.Sprintf("localhost:%d", port)}
	forwarded["Forwarded"] = []string{fmt.Sprintf("host=localhost:%d", port)}
	status, body := server.send(t, fmt.Sprintf("evil.test:%d", port), forwarded)
	expectRefusal(t, "forwarded headers", status, body, http.StatusForbidden, refusedHost)

	withOrigin := http.Header{"Origin": {"null"}}
	status, body = server.send(t, fmt.Sprintf("evil.test:%d", port), withOrigin)
	expectRefusal(t, "a refused Host with Origin", status, body, http.StatusForbidden, refusedHost)
}

func TestGuardOnIPv6Loopback(t *testing.T) {
	server := startGuarded(t, "[::1]:0")
	port := server.listener.Address().Port()
	if status, _ := server.send(t, fmt.Sprintf("[::1]:%d", port), server.bearer()); status != http.StatusOK {
		t.Fatalf("[::1]: status %d", status)
	}
	for _, host := range []string{fmt.Sprintf("127.0.0.1:%d", port), fmt.Sprintf("::1:%d", port)} {
		status, body := server.send(t, host, server.bearer())
		expectRefusal(t, "Host "+host+" on an IPv6 listener", status, body, http.StatusForbidden, refusedHost)
	}
}

func TestGuardOmittedHostPortMeansPort80(t *testing.T) {
	secret := newToken([]byte(wellFormedToken))
	reached := false
	guard := newGuard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }), secret,
		HostMatcher(nil).WithBoundAddress(netip.MustParseAddrPort("127.0.0.1:80")))
	request, _ := http.NewRequest(http.MethodGet, "http://localhost/api/capabilities", nil)
	request.RequestURI = "/api/capabilities"
	request.Header.Set("Authorization", "Bearer "+wellFormedToken)
	guard.ServeHTTP(discardResponse{}, request)
	if !reached {
		t.Fatal("Host localhost without a port was refused on port 80")
	}
}

func TestGuardRefusesTargetsOtherThanOriginForm(t *testing.T) {
	server := startGuarded(t, "127.0.0.1:0")
	address := server.listener.Address().String()
	for _, requestLine := range []string{
		"GET http://" + address + "/api/capabilities HTTP/1.1",
		"GET http://evil.test/api/capabilities HTTP/1.1",
		"GET * HTTP/1.1",
		"OPTIONS * HTTP/1.1",
		"CONNECT /api/capabilities HTTP/1.1",
		"CONNECT " + address + " HTTP/1.1",
	} {
		for _, extra := range []string{"Authorization: Bearer " + server.token + "\r\n", "Origin: null\r\n"} {
			status, body := server.sendRaw(t, requestLine+"\r\nHost: "+address+"\r\n"+extra+"\r\n")
			expectRefusal(t, requestLine, status, body, http.StatusForbidden, refusedTarget)
		}
	}
	if server.reached.Load() != 0 {
		t.Fatal("a request with another target form reached the API")
	}
}

func TestGuardChecksEveryRequestOnAKeptAliveConnection(t *testing.T) {
	server := startGuarded(t, "127.0.0.1:0")
	address := server.listener.Address().String()
	connection, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	reader := bufio.NewReader(connection)

	var statuses []int
	for _, authorization := range []string{"Authorization: Bearer " + server.token + "\r\n", ""} {
		fmt.Fprintf(connection, "GET /api/capabilities HTTP/1.1\r\nHost: %s\r\n%s\r\n", address, authorization)
		response, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatal(err)
		}
		var body json.RawMessage
		_ = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		statuses = append(statuses, response.StatusCode)
	}
	if statuses[0] != http.StatusOK || statuses[1] != http.StatusUnauthorized {
		t.Fatalf("statuses on one connection = %v, want [200 401]", statuses)
	}
}

type discardResponse struct{}

func (discardResponse) Header() http.Header            { return http.Header{} }
func (discardResponse) Write(data []byte) (int, error) { return len(data), nil }
func (discardResponse) WriteHeader(int)                {}
