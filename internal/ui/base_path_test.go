// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/varveio/varve/internal/loopback"
)

// builtIndex has what the built document gives the server to fill in: the
// nonce, the base path, and relative addresses of its own files.
const builtIndex = `<meta name="csp-nonce" content="` + cspNoncePlaceholder + `">` +
	`<meta name="varve-base-path" content="` + basePathPlaceholder + `">` +
	`<link rel="icon" href="./favicon.svg"><script type="module" src="./assets/index-abc.js"></script>`

func builtAssets() fstest.MapFS {
	return fstest.MapFS{
		"index.html":          {Data: []byte(builtIndex)},
		"assets/index-abc.js": {Data: []byte("console.log('ui')")},
		"favicon.svg":         {Data: []byte("<svg></svg>")},
	}
}

func TestBasePathValidation(t *testing.T) {
	for value, want := range map[string]string{
		"":             "",
		"/":            "",
		"/demo":        "/demo",
		"/demo/":       "/demo",
		"/team/demo-1": "/team/demo-1",
		"/a.b_c~d":     "/a.b_c~d",
		"/demo/s":      "/demo/s",
	} {
		got, err := cleanBasePath(value)
		if err != nil || got != want {
			t.Errorf("cleanBasePath(%q) = (%q, %v), want %q", value, got, err, want)
		}
		if err := (Options{BasePath: value}).Validate(); err != nil {
			t.Errorf("Validate() with base path %q = %v", value, err)
		}
	}

	for _, value := range []string{
		"demo", "//", "/demo//", "/demo//x", "/..", "/demo/..", "/demo/../x", "/./demo", "/demo?x=1", "/demo#x",
		"/de mo", "/demo%2Fx", `/demo\x`, "/dem\"o", "/<demo>", "/démo", "http://varve.example/demo",
	} {
		if got, err := cleanBasePath(value); err == nil {
			t.Errorf("cleanBasePath(%q) = %q, want an error", value, got)
		}
		if err := (Options{BasePath: value}).Validate(); err == nil {
			t.Errorf("Validate() admitted base path %q", value)
		}
	}

	// A base path never starts like one of the app's own addresses, in any case.
	for _, segment := range appSegments {
		for _, value := range []string{"/" + segment, "/" + strings.ToUpper(segment) + "/demo"} {
			if got, err := cleanBasePath(value); err == nil {
				t.Errorf("cleanBasePath(%q) = %q, want an error", value, got)
			}
		}
		if got, err := cleanBasePath("/demo/" + segment); err != nil || got != "/demo/"+segment {
			t.Errorf("cleanBasePath(%q) = (%q, %v), want it kept", "/demo/"+segment, got, err)
		}
	}
}

func TestHandlerAnswersOnlyUnderTheBasePath(t *testing.T) {
	var apiPaths []string
	api := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		apiPaths = append(apiPaths, request.URL.RequestURI())
		_, _ = response.Write([]byte(`{"items":[]}`))
	})
	now := time.Now()
	handler := newHandler(builtAssets(), api, testHosts(), "/demo", "bootstrap", "session", now.Add(time.Minute), func() time.Time { return now }, true)

	send := func(method, target, body string, header http.Header) *httptest.ResponseRecorder {
		t.Helper()
		request := newOriginRequest(method, testHost, target, strings.NewReader(body))
		for name, values := range header {
			request.Header.Set(name, values[0])
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if cookies := response.Header().Values("Set-Cookie"); len(cookies) != 0 {
			// The server keeps no cookie. One added later must carry Path=/demo/.
			t.Errorf("%s %s set cookies %q", method, target, cookies)
		}

		return response
	}

	const document = `<meta name="varve-base-path" content="/demo">` +
		`<link rel="icon" href="/demo/favicon.svg"><script type="module" src="/demo/assets/index-abc.js"></script>`
	for _, target := range []string{"/demo/", "/demo/index.html", "/demo/settings", "/demo/s/work/logs/build.txt", "/demo/inventories/work"} {
		response := send(http.MethodGet, target, "", nil)
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("GET %s: status %d, cache %q", target, response.Code, response.Header().Get("Cache-Control"))
		}
		assertDocumentNonce(t, response)
		if !strings.HasSuffix(response.Body.String(), document) {
			t.Fatalf("GET %s: document %q", target, response.Body.String())
		}
	}

	if response := send(http.MethodGet, "/demo/assets/index-abc.js", "", nil); response.Code != http.StatusOK ||
		response.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" || !strings.Contains(response.Body.String(), "console.log") {
		t.Fatalf("asset: status %d, cache %q, body %q", response.Code, response.Header().Get("Cache-Control"), response.Body.String())
	}
	if response := send(http.MethodGet, "/demo/favicon.svg", "", nil); response.Code != http.StatusOK {
		t.Fatalf("favicon: status %d", response.Code)
	}

	if response := send(http.MethodGet, "/demo/ui/config", "", nil); response.Code != http.StatusOK ||
		response.Header().Get("Cache-Control") != "no-store" || !strings.Contains(response.Body.String(), `"auth_required":true`) {
		t.Fatalf("config: status %d, cache %q, body %s", response.Code, response.Header().Get("Cache-Control"), response.Body.String())
	}
	json := http.Header{"Content-Type": {"application/json"}}
	if response := send(http.MethodPost, "/demo/ui/session", `{"bootstrap":"bootstrap"}`, json); response.Code != http.StatusOK ||
		response.Header().Get("Cache-Control") != "no-store" || !strings.Contains(response.Body.String(), `"token":"session"`) {
		t.Fatalf("session: status %d, cache %q, body %s", response.Code, response.Header().Get("Cache-Control"), response.Body.String())
	}

	session := http.Header{SessionHeader: {"session"}}
	if response := send(http.MethodGet, "/demo/api/v1/storage?limit=5", "", session); response.Code != http.StatusOK ||
		response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("API: status %d, cache %q", response.Code, response.Header().Get("Cache-Control"))
	}
	if response := send(http.MethodGet, "/demo/api/v1/storage", "", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("API without a session: status %d", response.Code)
	}
	// The API is given the path below the base path, as it is without one.
	if len(apiPaths) != 1 || apiPaths[0] != "/api/v1/storage?limit=5" {
		t.Fatalf("API saw %q", apiPaths)
	}

	for _, target := range []string{"/demo", "/demo?view=paths"} {
		response := send(http.MethodGet, target, "", nil)
		want := strings.Replace(target, "/demo", "/demo/", 1)
		if response.Code != http.StatusPermanentRedirect || response.Header().Get("Location") != want {
			t.Fatalf("GET %s: status %d, Location %q, want %q", target, response.Code, response.Header().Get("Location"), want)
		}
	}

	for _, target := range []string{
		"/", "/index.html", "/settings", "/s/work", "/assets/index-abc.js", "/favicon.svg", "/ui/config", "/ui/health", "/api/v1/storage",
		"/demox", "/demox/", "/demoui/config", "/demoassets/index-abc.js", "/other/demo/", "/Demo/", "/%64emo/", "/demo/demo/",
	} {
		response := send(http.MethodGet, target, "", session)
		if response.Code != http.StatusNotFound {
			t.Errorf("GET %s outside the base path: status %d, want 404", target, response.Code)
		}
		if strings.Contains(response.Body.String(), "varve-base-path") {
			t.Errorf("GET %s outside the base path answered the document", target)
		}
	}
	if response := send(http.MethodPost, "/ui/session", `{"bootstrap":"bootstrap"}`, json); response.Code != http.StatusNotFound {
		t.Errorf("session outside the base path: status %d", response.Code)
	}
	if len(apiPaths) != 1 {
		t.Fatalf("a request outside the base path reached the API: %q", apiPaths)
	}

	// Admission comes first, so a foreign Host is refused alike under the
	// base path and outside it. Only the health route tells it the base
	// path, which every address of the deployment shows anyway.
	for _, target := range []string{"/demo", "/demo/", "/", "/demo/api/v1/storage"} {
		request := newOriginRequest(http.MethodGet, "attacker.test", target, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Errorf("GET %s with a foreign Host: status %d, want 403", target, response.Code)
		}
	}
}

func TestDocumentWithoutABasePathStartsAtTheRoot(t *testing.T) {
	handler := newTestHandler(builtAssets(), http.NotFoundHandler(), time.Now())

	for _, target := range []string{"/", "/s/work/logs"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, newOriginRequest(http.MethodGet, testHost, target, nil))

		const want = `<meta name="varve-base-path" content="">` +
			`<link rel="icon" href="/favicon.svg"><script type="module" src="/assets/index-abc.js"></script>`
		if response.Code != http.StatusOK || !strings.HasSuffix(response.Body.String(), want) {
			t.Fatalf("GET %s: status %d, document %q", target, response.Code, response.Body.String())
		}
	}
}

func TestHealthAnswersAnyHostWithoutASession(t *testing.T) {
	api := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the health check reached the API")
	})
	for _, basePath := range []string{"", "/demo"} {
		handler := newHandler(builtAssets(), api, testHosts(), basePath, "bootstrap", "session", time.Now().Add(time.Minute), time.Now, true)

		for _, test := range []struct {
			method, host, origin string
			status               int
			body                 string
		}{
			{http.MethodGet, testHost, "", http.StatusOK, `{"status":"ok"}` + "\n"},
			// A probe names the address it dials, which no browser uses.
			{http.MethodGet, "10.0.0.7:8080", "", http.StatusOK, `{"status":"ok"}` + "\n"},
			{http.MethodGet, "", "", http.StatusOK, `{"status":"ok"}` + "\n"},
			{http.MethodGet, "attacker.test", "https://attacker.test", http.StatusOK, `{"status":"ok"}` + "\n"},
			{http.MethodHead, "10.0.0.7:8080", "", http.StatusOK, `{"status":"ok"}` + "\n"},
			{http.MethodPost, testHost, "", http.StatusMethodNotAllowed, ""},
		} {
			request := newOriginRequest(test.method, test.host, basePath+"/ui/health", nil)
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != test.status || response.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s/ui/health Host=%q: status %d, cache %q", test.method, basePath, test.host, response.Code, response.Header().Get("Cache-Control"))
			}
			if test.body != "" && response.Body.String() != test.body {
				t.Errorf("%s %s/ui/health Host=%q: body %q", test.method, basePath, test.host, response.Body.String())
			}
			if response.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Errorf("the health check answered a cross-origin read")
			}
			assertCommonSecurityHeaders(t, response)
		}

		// Only the exact route is exempt from the Host check.
		for _, target := range []string{basePath + "/ui/health/", basePath + "/ui/healthz", basePath + "/ui/config"} {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, newOriginRequest(http.MethodGet, "10.0.0.7:8080", target, nil))
			if response.Code != http.StatusForbidden {
				t.Errorf("GET %s with a foreign Host: status %d, want 403", target, response.Code)
			}
		}
	}
}

func TestListenOffLoopbackNeedsReadOnlyAndAnAllowedHost(t *testing.T) {
	hosts := []string{"varve.example"}
	for _, test := range []struct {
		name    string
		options Options
		missing []string
		refused bool
	}{
		{name: "wildcard, read-only, allowed host", options: Options{ListenAddress: "0.0.0.0:8080", ReadOnly: true, AllowedHosts: hosts}},
		{name: "IPv6 wildcard, read-only, allowed host", options: Options{ListenAddress: "[::]:8080", ReadOnly: true, AllowedHosts: hosts}},
		{name: "one interface, read-only, allowed host", options: Options{ListenAddress: "192.168.1.10:8080", ReadOnly: true, AllowedHosts: hosts}},
		{name: "without authentication", options: Options{ListenAddress: "0.0.0.0:8080", ReadOnly: true, AllowedHosts: hosts, NoAuth: true}},
		{name: "writable", options: Options{ListenAddress: "0.0.0.0:8080", AllowedHosts: hosts}, refused: true, missing: []string{"add --read-only"}},
		{name: "writable without authentication", options: Options{ListenAddress: "0.0.0.0:8080", AllowedHosts: hosts, NoAuth: true}, refused: true, missing: []string{"add --read-only"}},
		{name: "no allowed host", options: Options{ListenAddress: "0.0.0.0:8080", ReadOnly: true}, refused: true, missing: []string{"add --allowed-host"}},
		{name: "neither", options: Options{ListenAddress: "0.0.0.0:8080"}, refused: true, missing: []string{"add --read-only and --allowed-host"}},
		{name: "neither on one interface", options: Options{ListenAddress: "192.168.1.10:8080"}, refused: true, missing: []string{"add --read-only and --allowed-host"}},
		// A name is never resolved, so it is refused whatever else is given.
		{name: "host name", options: Options{ListenAddress: "varve.example:8080", ReadOnly: true, AllowedHosts: hosts}, refused: true},
		{name: "empty host", options: Options{ListenAddress: ":8080", ReadOnly: true, AllowedHosts: hosts}, refused: true},
		{name: "zoned address", options: Options{ListenAddress: "[fe80::1%eth0]:8080", ReadOnly: true, AllowedHosts: hosts}, refused: true},
		{name: "loopback stays as it was", options: Options{ListenAddress: "127.0.0.1:8080"}},
		{name: "loopback, read-only", options: Options{ListenAddress: "[::1]:8080", ReadOnly: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.options.Validate()
			if !test.refused {
				if err != nil {
					t.Fatalf("Validate() = %v", err)
				}
				return
			}

			if !errors.Is(err, loopback.ErrNotThisMachine) {
				t.Fatalf("Validate() = %v, want %v", err, loopback.ErrNotThisMachine)
			}
			for _, missing := range test.missing {
				if !strings.HasSuffix(err.Error(), missing) {
					t.Errorf("Validate() = %q, want it to end %q", err, missing)
				}
			}
			if len(test.missing) == 0 && strings.Contains(err.Error(), "add --") {
				t.Errorf("Validate() = %q names a flag that would not help", err)
			}
		})
	}
}

// TestRunServesAReadOnlyRecordOffLoopbackUnderABasePath binds every
// interface, as a container must, and answers the public name under the base
// path alone.
func TestRunServesAReadOnlyRecordOffLoopbackUnderABasePath(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	api := readOnlyStub{http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})}
	bound := make(chan string, 1)
	var output bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, api, &output, Options{
			ListenAddress: "0.0.0.0:0",
			AllowedHosts:  []string{"varve.example"},
			BasePath:      "/demo/",
			ReadOnly:      true,
			NoAuth:        true,
			NoOpen:        true,
		}, runtimeDependencies{
			listen: func(network, address string) (net.Listener, error) {
				if address != "0.0.0.0:0" {
					t.Errorf("listen(%q, %q)", network, address)
				}
				listener, err := net.Listen(network, address)
				if err == nil {
					_, port, _ := net.SplitHostPort(listener.Addr().String())
					bound <- net.JoinHostPort("127.0.0.1", port)
				}
				return listener, err
			},
			open: func(string) error { return nil },
			now:  time.Now,
		})
	}()

	var address string
	select {
	case address = <-bound:
	case err := <-done:
		t.Fatalf("run() = %v before listening", err)
	}
	_, port, _ := net.SplitHostPort(address)
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	for _, test := range []struct {
		target, host string
		headers      http.Header
		want         int
	}{
		// The load balancer forwards the public Host, without a port.
		{"/demo/ui/config", "varve.example", nil, http.StatusOK},
		{"/demo/ui/config", "varve.example:443", http.Header{"Origin": {"https://varve.example:443"}}, http.StatusOK},
		{"/demo/api/v1/record", "varve.example", http.Header{"Origin": {"https://varve.example"}}, http.StatusNoContent},
		{"/demo", "varve.example", nil, http.StatusPermanentRedirect},
		{"/ui/config", "varve.example", nil, http.StatusNotFound},
		{"/demo/ui/config", "other.example", nil, http.StatusForbidden},
		// A listener that is not loopback answers for the allowed names alone,
		// not for its own address or localhost.
		{"/demo/ui/config", "localhost:" + port, nil, http.StatusForbidden},
		{"/demo/ui/config", "0.0.0.0:" + port, nil, http.StatusForbidden},
		{"/demo/ui/config", "127.0.0.1:" + port, nil, http.StatusForbidden},
		// The proxy may forward the default port the browser left out of Origin.
		{"/demo/api/v1/record", "varve.example:443", http.Header{"Origin": {"https://varve.example"}}, http.StatusNoContent},
		// Forwarded headers name no Host the server answers for.
		{"/demo/ui/config", "other.example", http.Header{"X-Forwarded-Host": {"varve.example"}, "Forwarded": {"host=varve.example"}}, http.StatusForbidden},
		{"/demo/ui/config", address, nil, http.StatusForbidden},
		{"/demo/ui/health", address, nil, http.StatusOK},
	} {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+test.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = test.host
		for name, values := range test.headers {
			request.Header.Set(name, values[0])
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
		if response.StatusCode != test.want {
			t.Errorf("GET %s Host=%q %v: status %d, want %d", test.target, test.host, test.headers, response.StatusCode, test.want)
		}
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if want := "http://varve.example:" + port + "/demo/\n"; !strings.HasSuffix(output.String(), want) {
		t.Errorf("stderr = %q, want it to end with the launch URL %q", output.String(), want)
	}
}

// TestRoutesAreMatchedOnTheEscapedPath holds the handler to the path as the
// request spells it, with and without a base path: an encoded, dotted,
// doubled or recased form of the prefix, of a route or of a separator is not
// that route, for the health check, the redirect, /ui, /api and a file alike.
func TestRoutesAreMatchedOnTheEscapedPath(t *testing.T) {
	const foreign = "attacker.test"
	api := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})

	for _, basePath := range []string{"", "/demo"} {
		handler := newHandler(builtAssets(), api, testHosts(), basePath, "", "", time.Now(), time.Now, false)
		status := func(method, host, target string) int {
			t.Helper()
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, newOriginRequest(method, host, target, nil))
			if response.Code == http.StatusOK && strings.Contains(target, "health") && host == foreign && target != basePath+"/ui/health" {
				t.Errorf("GET %s answered the health check to a foreign Host", target)
			}

			return response.Code
		}

		// The routes as they are spelled.
		for target, want := range map[string]int{
			"/ui/health":           http.StatusOK,
			"/ui/config":           http.StatusOK,
			"/api/v1/record":       http.StatusNoContent,
			"/assets/index-abc.js": http.StatusOK,
			"/favicon.svg":         http.StatusOK,
			"/s/work/C%3A/a%2Fb":   http.StatusOK,
		} {
			if got := status(http.MethodGet, testHost, basePath+target); got != want {
				t.Errorf("base %q: GET %s: status %d, want %d", basePath, target, got, want)
			}
		}

		// No other spelling of the health route passes a foreign Host.
		for _, target := range []string{
			"/ui%2fhealth", "/ui%2Fhealth", "/%75i/health", "/ui/%68ealth", "/ui/health%00", "/ui/health/", "/ui//health", "//ui/health",
			"/./ui/health", "/ui/./health", "/x/../ui/health", "/%2e/ui/health", "/ui/%2e%2e/ui/health", "/UI/health", "/ui/Health", "/ui/health;x",
		} {
			if got := status(http.MethodGet, foreign, basePath+target); got != http.StatusForbidden {
				t.Errorf("base %q: GET %s with a foreign Host: status %d, want 403", basePath, target, got)
			}
			if got := status(http.MethodGet, testHost, basePath+target); got != http.StatusNotFound {
				t.Errorf("base %q: GET %s: status %d, want 404", basePath, target, got)
			}
		}

		// Nor does another spelling of a route or of a file name it.
		for _, target := range []string{
			"/ui%2fconfig", "/%75i/config", "/ui/confi%67", "/ui//config", "/ui/./config", "/ui/x/../config", "/UI/config", "/ui/config/",
			"/ui%2fsession", "/ui/%73ession",
			"/assets%2findex-abc.js", "/assets/index-abc%2ejs", "/%61ssets/index-abc.js", "/assets//index-abc.js", "/assets/./index-abc.js",
			"/assets/x/../index-abc.js", "/Assets/index-abc.js", "/favicon%2esvg", "/index%2ehtml", "/%69ndex.html",
		} {
			if got := status(http.MethodGet, testHost, basePath+target); got != http.StatusNotFound {
				t.Errorf("base %q: GET %s: status %d, want 404", basePath, target, got)
			}
		}
		if got := status(http.MethodPost, testHost, basePath+"/ui%2fsession"); got != http.StatusMethodNotAllowed && got != http.StatusNotFound {
			t.Errorf("base %q: POST /ui%%2fsession: status %d, want it refused", basePath, got)
		}
		for _, target := range []string{"/api%2fv1/record", "/%61pi/v1/record", "/API/v1/record", "/api/v1%2frecord", "/api//v1/record", "/api/./v1/record", "/api/v1/../v1/record"} {
			if got := status(http.MethodGet, testHost, basePath+target); got == http.StatusNoContent || got == http.StatusOK {
				t.Errorf("base %q: GET %s reached the API: status %d", basePath, target, got)
			}
		}
	}

	// Another spelling of the prefix is outside it: no redirect, no page, and
	// no health check for a foreign Host.
	handler := newHandler(builtAssets(), api, testHosts(), "/demo", "", "", time.Now(), time.Now, false)
	for _, prefix := range []string{"/%64emo", "/dem%6f", "/%2fdemo", "/Demo", "/DEMO", "//demo", "/./demo", "/x/../demo", "/demo/../demo", "/demo/.", "/demo%2f", "/demo%2F", "/demo%00", "/demo;x"} {
		for _, rest := range []string{"", "/", "/ui/health", "/ui/config", "/assets/index-abc.js", "/api/v1/record"} {
			target := prefix + rest
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, newOriginRequest(http.MethodGet, testHost, target, nil))
			if response.Code != http.StatusNotFound {
				t.Errorf("GET %s: status %d, Location %q, want 404", target, response.Code, response.Header().Get("Location"))
			}

			response = httptest.NewRecorder()
			handler.ServeHTTP(response, newOriginRequest(http.MethodGet, foreign, target, nil))
			if response.Code != http.StatusForbidden {
				t.Errorf("GET %s with a foreign Host: status %d, want 403", target, response.Code)
			}
		}
	}
}

func TestOriginNamesHostWithDefaultPortsAlike(t *testing.T) {
	for _, test := range []struct {
		origin, host string
		want         bool
	}{
		{"https://varve.example", "varve.example", true},
		{"http://varve.example", "varve.example", true},
		// The default port of the Origin's scheme is no port, on either side.
		{"https://varve.example", "varve.example:443", true},
		{"https://varve.example:443", "varve.example", true},
		{"https://varve.example:443", "varve.example:443", true},
		{"http://varve.example", "varve.example:80", true},
		{"http://varve.example:80", "varve.example", true},
		// Any other port is spelled alike in both, as before.
		{"https://varve.example:8443", "varve.example:8443", true},
		{"http://127.0.0.1:7400", "127.0.0.1:7400", true},
		{"http://[::1]:7400", "[::1]:7400", true},
		{"http://varve.example:443", "varve.example:443", true},
		{"https://varve.example:80", "varve.example:80", true},
		{"https://varve.example", "varve.example:8443", false},
		{"https://varve.example:8443", "varve.example", false},
		{"https://varve.example:8443", "varve.example:443", false},
		{"https://varve.example:8443", "varve.example:8444", false},
		// The other scheme's default port is a port like any other.
		{"https://varve.example", "varve.example:80", false},
		{"https://varve.example:80", "varve.example", false},
		{"http://varve.example", "varve.example:443", false},
		{"http://varve.example:443", "varve.example", false},
		{"https://varve.example:443:443", "varve.example", false},
		{"https://other.example", "varve.example", false},
		{"https://varve.example.other.example", "varve.example", false},
		{"https://varve.example/", "varve.example", false},
		{"https://varve.example", "varve.example.", false},
		{"HTTPS://varve.example", "varve.example", false},
		{"ftp://varve.example", "varve.example", false},
		{"//varve.example", "varve.example", false},
		{"varve.example", "varve.example", false},
		{"null", "null", false},
		{"", "", false},
	} {
		if got := originNamesHost(test.origin, test.host); got != test.want {
			t.Errorf("originNamesHost(%q, %q) = %t, want %t", test.origin, test.host, got, test.want)
		}
	}
}

func TestDocumentNeedsExactlyOneBasePathPlaceholder(t *testing.T) {
	for _, document := range []string{"<main></main>", basePathPlaceholder + basePathPlaceholder} {
		if rendered, err := injectBasePath([]byte(document), "/demo"); err == nil {
			t.Errorf("injectBasePath(%q) = %q, want an error", document, rendered)
		}
	}

	index := `<meta name="csp-nonce" content="` + cspNoncePlaceholder + `"><main>Varve UI</main>`
	handler := newTestHandler(fstest.MapFS{"index.html": {Data: []byte(index)}}, http.NotFoundHandler(), time.Now())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, newOriginRequest(http.MethodGet, testHost, "/", nil))
	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "Varve UI") {
		t.Fatalf("a document without the placeholder: status %d, body %q", response.Code, response.Body.String())
	}
}
