// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/varveio/varve/internal/loopback"
)

const testHost = "127.0.0.1:4242"

func testHosts() loopback.HostMatcher {
	return loopback.HostMatcher(nil).WithBoundAddress(netip.MustParseAddrPort(testHost))
}

// newOriginRequest is a request to host whose target is in origin form, as a
// browser sends it.
func newOriginRequest(method, host, target string, body io.Reader) *http.Request {
	request := httptest.NewRequest(method, target, body)
	request.Host = host

	return request
}

func TestAllowedHostsStillRequireSameOriginAndSession(t *testing.T) {
	api := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})
	hosts, err := loopback.ParseAllowedHosts([]string{"localhost:8080", "192.168.1.10:8080", "forward.example:80"})
	if err != nil {
		t.Fatal(err)
	}
	handler := newHandler(fstest.MapFS{}, api, hosts, "", "bootstrap", "session", time.Now().Add(time.Minute), time.Now, true)

	for _, test := range []struct {
		host, origin, token string
		emptyOrigin         bool
		want                int
	}{
		{host: "localhost:8080", origin: "http://localhost:8080", token: "session", want: http.StatusNoContent},
		{host: "192.168.1.10:8080", origin: "http://192.168.1.10:8080", token: "session", want: http.StatusNoContent},
		{host: "forward.example", origin: "https://forward.example", token: "session", want: http.StatusNoContent},
		{host: "forward.example", token: "session", want: http.StatusNoContent},
		{host: "forward.example", token: "session", emptyOrigin: true, want: http.StatusForbidden},
		{host: "forward.example", origin: "https://foreign.example", token: "session", want: http.StatusForbidden},
		{host: "forward.example", origin: "null", token: "session", want: http.StatusForbidden},
		{host: "forward.example", origin: "https://forward.example", want: http.StatusUnauthorized},
	} {
		request := newOriginRequest(http.MethodGet, test.host, "/api/v1/record", nil)
		if test.origin != "" || test.emptyOrigin {
			request.Header.Set("Origin", test.origin)
		}
		request.Header.Set(SessionHeader, test.token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.want {
			t.Errorf("Host=%q Origin=%q: status=%d, want %d", test.host, test.origin, response.Code, test.want)
		}
	}
}

func TestAssetsAndSPAFallbackCarrySecurityAndCachePolicy(t *testing.T) {
	assets := fstest.MapFS{
		"index.html":          &fstest.MapFile{Data: []byte(`<meta name="csp-nonce" content="` + cspNoncePlaceholder + `"><meta name="varve-base-path" content="` + basePathPlaceholder + `"><main>Varve UI</main>`)},
		"assets/index-abc.js": &fstest.MapFile{Data: []byte("console.log('ui')")},
		"favicon.svg":         &fstest.MapFile{Data: []byte("<svg></svg>")},
	}
	handler := newTestHandler(assets, http.NotFoundHandler(), time.Now())
	nonces := make(map[string]bool)

	for _, test := range []struct {
		path, cache, content string
	}{
		{path: "/", cache: "no-cache", content: "Varve UI"},
		{path: "/index.html", cache: "no-cache", content: "Varve UI"},
		{path: "/s/work/logs/build.txt", cache: "no-cache", content: "Varve UI"},
		{path: "/s/archive//a/%2E", cache: "no-cache", content: "Varve UI"},
		{path: "/setup", cache: "no-cache", content: "Varve UI"},
		{path: "/settings", cache: "no-cache", content: "Varve UI"},
		{path: "/add-storage", cache: "no-cache", content: "Varve UI"},
		{path: "/inventories", cache: "no-cache", content: "Varve UI"},
		{path: "/inventories/work", cache: "no-cache", content: "Varve UI"},
		{path: "/inventories/bk_00000000000000000000", cache: "no-cache", content: "Varve UI"},
		{path: "/assets/index-abc.js", cache: "public, max-age=31536000, immutable", content: "console.log"},
		{path: "/favicon.svg", cache: "no-cache", content: "<svg>"},
	} {
		request := newOriginRequest(http.MethodGet, testHost, test.path, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)

		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != test.cache {
			t.Fatalf("GET %s status = %d cache = %q", test.path, response.Code, response.Header().Get("Cache-Control"))
		}
		if !bytes.Contains(response.Body.Bytes(), []byte(test.content)) {
			t.Fatalf("GET %s body = %q", test.path, response.Body.String())
		}
		if test.content == "Varve UI" {
			nonce := assertDocumentNonce(t, response)
			if nonces[nonce] {
				t.Fatalf("GET %s reused nonce %q", test.path, nonce)
			}
			nonces[nonce] = true
		} else {
			assertSecurityHeaders(t, response)
		}
	}

	headRequest := newOriginRequest(http.MethodHead, testHost, "/s/work/report.txt", nil)
	headResponse := httptest.NewRecorder()
	handler.ServeHTTP(headResponse, headRequest)
	if headResponse.Code != http.StatusOK || headResponse.Header().Get("Cache-Control") != "no-cache" || headResponse.Body.Len() != 0 {
		t.Fatalf("HEAD deep route status = %d cache = %q body = %q", headResponse.Code, headResponse.Header().Get("Cache-Control"), headResponse.Body.String())
	}
	assertCSPNonce(t, headResponse.Header().Get("Content-Security-Policy"))

	for _, requestPath := range []string{"/assets/missing.js", "/filesystems/", "/ui/other", "/unrelated", "/setupx", "/setup/", "/settingsx", "/settings/", "/add-storagex", "/add-storage/", "/inventoriesx", "/inventories/", "/inventories/work/x", "/inventories/a", "/m/devbox"} {
		request := newOriginRequest(http.MethodGet, testHost, requestPath, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d", requestPath, response.Code)
		}
	}

	for _, test := range []struct {
		path string
		want int
	}{
		{path: "/s/work//child", want: http.StatusOK},
		{path: "/s%2Fwork", want: http.StatusNotFound},
		{path: "/fs/work", want: http.StatusNotFound},
		{path: "/storage", want: http.StatusNotFound},
	} {
		request := newOriginRequest(http.MethodGet, testHost, test.path, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.want {
			t.Fatalf("raw path %s status = %d, want %d", test.path, response.Code, test.want)
		}
	}
}

func TestBootstrapExchangeIsSingleUseAndExpires(t *testing.T) {
	now := time.Unix(100, 0)
	handler := newTestHandler(fstest.MapFS{}, http.NotFoundHandler(), now)

	configRequest := newOriginRequest(http.MethodGet, testHost, "/ui/config", nil)
	configResponse := httptest.NewRecorder()
	handler.ServeHTTP(configResponse, configRequest)
	if configResponse.Code != http.StatusOK || configResponse.Header().Get("Cache-Control") != "no-store" || !strings.Contains(configResponse.Body.String(), `"auth_required":true`) {
		t.Fatalf("config status = %d cache = %q body = %s", configResponse.Code, configResponse.Header().Get("Cache-Control"), configResponse.Body.String())
	}

	response := exchange(t, handler, "bootstrap")
	if response.Code != http.StatusOK {
		t.Fatalf("first exchange status = %d body = %s", response.Code, response.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["token"] != "session" {
		t.Fatalf("session token = %q", body["token"])
	}

	response = exchange(t, handler, "bootstrap")
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("reused exchange status = %d", response.Code)
	}

	expired := newHandler(fstest.MapFS{}, http.NotFoundHandler(), testHosts(), "", "bootstrap", "session", now, func() time.Time { return now }, true)
	response = exchange(t, expired, "bootstrap")
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("expired exchange status = %d", response.Code)
	}
}

func TestConcurrentBootstrapExchangeHasOneWinner(t *testing.T) {
	handler := newTestHandler(fstest.MapFS{}, http.NotFoundHandler(), time.Now())
	statuses := make(chan int, 8)
	var wait sync.WaitGroup
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			statuses <- exchange(t, handler, "bootstrap").Code
		}()
	}
	wait.Wait()
	close(statuses)

	successes := 0
	for status := range statuses {
		if status == http.StatusOK {
			successes++
		} else if status != http.StatusUnauthorized {
			t.Fatalf("exchange status = %d", status)
		}
	}
	if successes != 1 {
		t.Fatalf("successful exchanges = %d", successes)
	}
}

func TestBootstrapExchangeRejectsInvalidBodies(t *testing.T) {
	for _, test := range []struct {
		name, body, contentType string
	}{
		{name: "wrong content type", body: `{"bootstrap":"bootstrap"}`, contentType: "text/plain"},
		{name: "null", body: "null", contentType: "application/json"},
		{name: "wrong bootstrap type", body: `{"bootstrap":42}`, contentType: "application/json"},
		{name: "unknown field", body: `{"bootstrap":"bootstrap","extra":true}`, contentType: "application/json"},
		{name: "oversized", body: `{"bootstrap":"` + strings.Repeat("x", 5<<10) + `"}`, contentType: "application/json"},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler := newTestHandler(fstest.MapFS{}, http.NotFoundHandler(), time.Now())
			request := newOriginRequest(http.MethodPost, testHost, "/ui/session", strings.NewReader(test.body))
			request.Header.Set("Content-Type", test.contentType)
			request.Header.Set("Origin", "http://"+testHost)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestAPIAllowlistAdmitsV1RoutesOnly(t *testing.T) {
	const (
		id          = "fs_00000000000000000000"
		bucketID    = "bk_00000000000000000000"
		machineID   = "mch_00000000000000000000"
		inventoryID = "inv_00000000000000000000"
	)
	for _, test := range []struct {
		method, path string
		want         bool
	}{
		{method: http.MethodGet, path: "/api/v1/record", want: true},
		{method: http.MethodGet, path: "/api/v1/storage", want: true},
		{method: http.MethodGet, path: "/api/v1/storage/" + id, want: true},
		{method: http.MethodGet, path: "/api/v1/storage/" + id + "/path", want: true},
		{method: http.MethodPatch, path: "/api/v1/storage/" + id + "/path", want: true},
		{method: http.MethodPost, path: "/api/v1/storage/" + id + "/path/refresh", want: true},
		{method: http.MethodGet, path: "/api/v1/machines/" + machineID, want: true},
		{method: http.MethodGet, path: "/api/v1/inventories/" + inventoryID, want: true},
		{method: http.MethodPost, path: "/api/v1/storage/" + bucketID + "/inventories", want: true},
		{method: http.MethodPut, path: "/api/v1/storage/" + id + "/path", want: false},
		{method: http.MethodGet, path: "/api/v1/storage/FS_INVALID/path", want: false},
		{method: http.MethodGet, path: "/api/v1/storage/" + id + "/path/", want: false},
		{method: http.MethodGet, path: "/api/v1/storage/" + id + "%2Fpath", want: false},
		{method: http.MethodGet, path: "/api/v1/record/x", want: false},
		{method: http.MethodGet, path: "/api/v1", want: false},
		{method: http.MethodGet, path: "/api/record", want: false},
		{method: http.MethodGet, path: "/api/capabilities", want: false},
		{method: http.MethodGet, path: "/api/machine", want: false},
		{method: http.MethodPut, path: "/api/machine", want: false},
		{method: http.MethodGet, path: "/api/machine/mounts", want: false},
		{method: http.MethodGet, path: "/api/machines", want: false},
		{method: http.MethodGet, path: "/api/machines/id/" + machineID + "/usage", want: false},
		{method: http.MethodGet, path: "/api/filesystems", want: false},
		{method: http.MethodPost, path: "/api/filesystems", want: false},
		{method: http.MethodGet, path: "/api/filesystems/id/" + id, want: false},
		{method: http.MethodGet, path: "/api/buckets", want: false},
		{method: http.MethodPost, path: "/api/buckets", want: false},
		{method: http.MethodGet, path: "/api/buckets/id/" + bucketID, want: false},
		{method: http.MethodGet, path: "/api/cloud-accounts", want: false},
		{method: http.MethodGet, path: "/api/storage/tag-keys", want: false},
		{method: http.MethodGet, path: "/api/inventories", want: false},
		{method: http.MethodPost, path: "/api/storage/query", want: false},
		{method: http.MethodGet, path: "/api/storage/id/" + id + "/prefixes/a/", want: false},
		{method: http.MethodGet, path: "/api/storage/id/" + id + "/children", want: false},
		{method: http.MethodGet, path: "/api/storage/id/" + id + "/usage", want: false},
		{method: http.MethodPut, path: "/api/storage/id/" + id + "/registration/a/", want: false},
		{method: http.MethodPost, path: "/api/storage/id/" + id + "/refresh", want: false},
		{method: http.MethodPut, path: "/api/storage/id/" + id + "/description", want: false},
		{method: http.MethodPatch, path: "/api/storage/id/" + id + "/tags", want: false},
		{method: http.MethodPatch, path: "/api/storage/id/" + id + "/attributes", want: false},
		{method: http.MethodPost, path: "/api/storage/id/" + bucketID + "/inventories", want: false},
		{method: http.MethodPost, path: "/api/storage/id/" + bucketID + "/inventories/import", want: false},
		{method: http.MethodGet, path: "/api/storage/id/" + bucketID + "/inventories/" + inventoryID, want: false},
		{method: http.MethodPost, path: "/api/storage/id/" + bucketID + "/inventories/" + inventoryID + "/cancel", want: false},
		{method: http.MethodPost, path: "/api/storage/id/" + bucketID + "/inventory", want: false},
	} {
		if _, got := allowedAPI(test.method, test.path); got != test.want {
			t.Errorf("allowedAPI(%q, %q) = %v, want %v", test.method, test.path, got, test.want)
		}
	}
}

func TestAPIGuardRejectsTokensHostsOriginsAndMutations(t *testing.T) {
	const (
		pathRoute = "/api/v1/storage/fs_00000000000000000000/path"
		refresh   = pathRoute + "/refresh"
	)
	apiCalls := 0
	api := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		apiCalls++
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"items":[]}`))
	})
	handler := newTestHandler(fstest.MapFS{}, api, time.Now())

	for _, test := range []struct {
		name, method, path, host, origin, token string
		want                                    int
	}{
		{name: "missing token", method: http.MethodGet, path: "/api/v1/storage", host: testHost, want: http.StatusUnauthorized},
		{name: "wrong token", method: http.MethodGet, path: "/api/v1/storage", host: testHost, token: "wrong", want: http.StatusUnauthorized},
		{name: "foreign host", method: http.MethodGet, path: "/api/v1/storage", host: "attacker.test", token: "session", want: http.StatusForbidden},
		{name: "foreign origin", method: http.MethodGet, path: "/api/v1/storage", host: testHost, origin: "https://attacker.test", token: "session", want: http.StatusForbidden},
		{name: "missing token for mutation", method: http.MethodPatch, path: pathRoute + "?path=logs", host: testHost, want: http.StatusUnauthorized},
		{name: "foreign host for mutation", method: http.MethodPatch, path: pathRoute + "?path=logs", host: "attacker.test", token: "session", want: http.StatusForbidden},
		{name: "foreign origin for mutation", method: http.MethodPatch, path: pathRoute + "?path=logs", host: testHost, origin: "https://attacker.test", token: "session", want: http.StatusForbidden},
		{name: "invalid mutation ID", method: http.MethodPatch, path: "/api/v1/storage/FS_INVALID/path?path=logs", host: testHost, token: "session", want: http.StatusMethodNotAllowed},
		{name: "encoded mutation route separator", method: http.MethodPatch, path: "/api/v1/storage/fs_00000000000000000000%2Fpath?path=logs", host: testHost, token: "session", want: http.StatusMethodNotAllowed},
		{name: "refresh without its path", method: http.MethodPost, path: refresh, host: testHost, token: "session", want: http.StatusMethodNotAllowed},
		{name: "refresh with another query key", method: http.MethodPost, path: refresh + "?path=logs&limit=1", host: testHost, token: "session", want: http.StatusMethodNotAllowed},
		{name: "foreign origin for refresh", method: http.MethodPost, path: refresh + "?path=logs", host: testHost, origin: "https://attacker.test", token: "session", want: http.StatusForbidden},
		{name: "old route", method: http.MethodGet, path: "/api/filesystems", host: testHost, token: "session", want: http.StatusMethodNotAllowed},
		{name: "unrelated mutation", method: http.MethodDelete, path: "/api/v1/storage/fs_00000000000000000000", host: testHost, origin: "http://" + testHost, token: "session", want: http.StatusMethodNotAllowed},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := newOriginRequest(test.method, test.host, test.path, nil)
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			request.Header.Set(SessionHeader, test.token)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != test.want {
				t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("cache = %q", response.Header().Get("Cache-Control"))
			}
			if response.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatal("CORS permission was emitted")
			}
		})
	}
	if apiCalls != 0 {
		t.Fatalf("rejected requests reached API %d times", apiCalls)
	}

	for _, test := range []struct {
		method, path, mediaType, body string
	}{
		{method: http.MethodGet, path: "/api/v1/storage?limit=500&cursor=next"},
		{method: http.MethodPost, path: "/api/v1/paths/query", mediaType: "application/json", body: `{}`},
		{method: http.MethodGet, path: pathRoute + "?path=logs"},
		{method: http.MethodPost, path: refresh + "?path=logs", mediaType: "application/json", body: `{"source":"live"}`},
		{method: http.MethodPatch, path: pathRoute + "?path=logs", mediaType: "application/merge-patch+json", body: `{"tags":{"owner":"team"}}`},
		{method: http.MethodPatch, path: pathRoute + "?path=logs", mediaType: "application/merge-patch+json", body: `{"description":null}`},
	} {
		request := newOriginRequest(test.method, testHost, test.path, strings.NewReader(test.body))
		request.Header.Set("Origin", "http://"+testHost)
		request.Header.Set(SessionHeader, "session")
		if test.mediaType != "" {
			request.Header.Set("Content-Type", test.mediaType)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("%s %s status = %d body = %s", test.method, test.path, response.Code, response.Body.String())
		}
		assertSecurityHeaders(t, response)
	}
	if apiCalls != 6 {
		t.Fatalf("allowed API calls = %d", apiCalls)
	}
}

func TestNoAuthAllowsPermittedAPIWithoutSession(t *testing.T) {
	apiCalls := 0
	api := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		apiCalls++
		_, _ = response.Write([]byte(`{"items":[]}`))
	})
	handler := newHandler(fstest.MapFS{}, api, testHosts(), "", "", "", time.Now(), time.Now, false)

	request := newOriginRequest(http.MethodGet, testHost, "/ui/config", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || !strings.Contains(response.Body.String(), `"auth_required":false`) {
		t.Fatalf("config status = %d cache = %q body = %s", response.Code, response.Header().Get("Cache-Control"), response.Body.String())
	}

	request = newOriginRequest(http.MethodGet, testHost, "/api/v1/storage", nil)
	request.Header.Set("Origin", "http://"+testHost)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || apiCalls != 1 {
		t.Fatalf("read without session status = %d calls = %d", response.Code, apiCalls)
	}

	request = newOriginRequest(http.MethodPatch, testHost, "/api/v1/storage/fs_00000000000000000000/path?path=logs", bytes.NewBufferString(`{"tags":{"owner":"team"}}`))
	request.Header.Set("Origin", "http://"+testHost)
	request.Header.Set("Content-Type", "application/merge-patch+json")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || apiCalls != 2 {
		t.Fatalf("mutation without session status = %d calls = %d", response.Code, apiCalls)
	}

	for _, test := range []struct {
		name, method, path, host, origin string
		want                             int
	}{
		{name: "foreign host", method: http.MethodGet, path: "/api/v1/storage", host: "attacker.test", want: http.StatusForbidden},
		{name: "foreign origin", method: http.MethodGet, path: "/api/v1/storage", host: testHost, origin: "https://attacker.test", want: http.StatusForbidden},
		{name: "old route", method: http.MethodGet, path: "/api/filesystems", host: testHost, origin: "http://" + testHost, want: http.StatusMethodNotAllowed},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := newOriginRequest(test.method, test.host, test.path, nil)
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.want {
				t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
			}
		})
	}
	if apiCalls != 2 {
		t.Fatalf("rejected no-auth requests reached API %d times", apiCalls)
	}
}

// TestPathEditAtTheAPIBodyBudgetPassesTheBridge checks that the bridge
// forwards a path edit of exactly the API's body budget, 1 MiB as sent
// (api/v1, *The size of a body*), and refuses one byte more before it
// reaches the API. The API, not the bridge, checks what a member holds.
func TestPathEditAtTheAPIBodyBudgetPassesTheBridge(t *testing.T) {
	const apiBodyBudget = 1 << 20
	apiCalls := 0
	api := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		if len(body) != apiBodyBudget {
			t.Errorf("forwarded body = %d bytes, want %d", len(body), apiBodyBudget)
		}
		apiCalls++
		response.WriteHeader(http.StatusOK)
	})
	handler := newTestHandler(fstest.MapFS{}, api, time.Now())
	largest := `{"description":"` + strings.Repeat("n", apiBodyBudget-len(`{"description":""}`)) + `"}`

	for _, test := range []struct {
		name, body string
		want       int
	}{
		{name: "at the budget", body: largest, want: http.StatusOK},
		{name: "over the budget", body: largest + " ", want: http.StatusMethodNotAllowed},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := newOriginRequest(http.MethodPatch, testHost, "/api/v1/storage/fs_00000000000000000000/path?path=logs", strings.NewReader(test.body))
			request.Header.Set(SessionHeader, "session")
			request.Header.Set("Content-Type", "application/merge-patch+json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.want {
				t.Fatalf("status = %d, want %d, body = %s", response.Code, test.want, response.Body.String())
			}
		})
	}
	if apiCalls != 1 {
		t.Fatalf("API calls = %d, want 1", apiCalls)
	}
}

// TestQueryPathsBodyIsHeldAsTheWritesAre checks that the v1 POST passes its
// body whole and is refused without a session, from a foreign origin, or with
// a body longer than maxShapedBody, before it reaches the API.
func TestQueryPathsBodyIsHeldAsTheWritesAre(t *testing.T) {
	const route = "/api/v1/paths/query"
	var forwarded []string
	api := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		forwarded = append(forwarded, request.Header.Get("Content-Type")+" "+string(body))
		response.WriteHeader(http.StatusOK)
	})
	handler := newTestHandler(fstest.MapFS{}, api, time.Now())
	query := `{"filter":{"terms":["atlas"]},"limit":50}`
	largest := `{"cursor":"` + strings.Repeat("c", maxShapedBody-len(`{"cursor":""}`)) + `"}`

	for _, test := range []struct {
		name, origin, token, body string
		want                      int
	}{
		{name: "admitted", origin: "http://" + testHost, token: "session", body: query, want: http.StatusOK},
		{name: "at the limit", token: "session", body: largest, want: http.StatusOK},
		{name: "over the limit", token: "session", body: largest + " ", want: http.StatusMethodNotAllowed},
		{name: "no session", origin: "http://" + testHost, body: query, want: http.StatusUnauthorized},
		{name: "foreign origin", origin: "https://attacker.test", token: "session", body: query, want: http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			forwarded = nil
			request := newOriginRequest(http.MethodPost, testHost, route, strings.NewReader(test.body))
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			request.Header.Set(SessionHeader, test.token)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != test.want {
				t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
			}
			if test.want != http.StatusOK {
				if len(forwarded) != 0 {
					t.Fatal("refused request reached the API")
				}
				return
			}
			if want := "application/json " + test.body; len(forwarded) != 1 || forwarded[0] != want {
				t.Fatalf("forwarded %.80q, want %.80q", forwarded, want)
			}
		})
	}
}

func TestV1InventoryWritesReachTheAPIWithTheBodyRead(t *testing.T) {
	var forwarded []string
	api := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		forwarded = append(forwarded, request.Method+" "+request.URL.Path+" "+string(body))
		response.WriteHeader(http.StatusOK)
	})
	handler := newTestHandler(fstest.MapFS{}, api, time.Now())

	for _, test := range []struct {
		route, body, origin, token string
		want                       int
	}{
		{route: "/api/v1/storage/archive/inventories", body: `{"anonymous":true}`, token: "session", want: http.StatusOK},
		{route: "/api/v1/storage/archive/inventories/commit", body: `{"location":"s3://listings/run/"}`, token: "session", want: http.StatusOK},
		{route: "/api/v1/inventories/inv_d6jd41gfctc5g3p2m7j0/cancel", token: "session", want: http.StatusOK},
		{route: "/api/v1/inventories/inv_d6jd41gfctc5g3p2m7j0/resume", origin: "http://" + testHost, token: "session", want: http.StatusOK},
		{route: "/api/v1/storage/archive/inventories/commit", body: `{"location":"s3://listings/run/"}`, want: http.StatusUnauthorized},
		{route: "/api/v1/inventories/inv_d6jd41gfctc5g3p2m7j0/cancel", origin: "https://attacker.test", token: "session", want: http.StatusForbidden},
	} {
		t.Run(test.route, func(t *testing.T) {
			forwarded = nil
			request := newOriginRequest(http.MethodPost, testHost, test.route, strings.NewReader(test.body))
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			request.Header.Set(SessionHeader, test.token)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != test.want {
				t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
			}
			want := []string{"POST " + test.route + " " + test.body}
			if test.want != http.StatusOK {
				want = nil
			}
			if !slices.Equal(forwarded, want) {
				t.Fatalf("forwarded %q, want %q", forwarded, want)
			}
		})
	}
}

func TestMoreThanOneOriginFieldIsRefusedOnEveryRoute(t *testing.T) {
	reached := false
	api := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		reached = true
		response.WriteHeader(http.StatusNoContent)
	})
	handler := newTestHandler(fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}, api, time.Now())
	allowed := "http://" + testHost

	for _, target := range []string{"/api/v1/paths/query", "/api/v1/record", "/ui/config", "/ui/session", "/"} {
		for _, second := range []string{"https://attacker.test", allowed} {
			method := http.MethodGet
			if target == "/api/v1/paths/query" || target == "/ui/session" {
				method = http.MethodPost
			}
			request := newOriginRequest(method, testHost, target, strings.NewReader("{}"))
			request.Header.Set(SessionHeader, "session")
			request.Header.Set("Content-Type", "application/json")
			request.Header["Origin"] = []string{allowed, second}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != http.StatusForbidden {
				t.Errorf("%s %s with Origin %s and %s: status %d, want 403", method, target, allowed, second, response.Code)
			}
		}
	}
	if reached {
		t.Fatal("a request with two Origin fields reached the API")
	}
}

// TestChunkedBodyBesideALengthReachesTheAPIAsTheBridgeReadIt sends, over a raw
// connection, a query framed both chunked and with a Content-Length. The
// server drops the length before the bridge runs, so the bridge checks the
// chunked body under its usual limit and the API, in the same process, reads
// those very bytes: there is no second reading of the framing behind it.
func TestChunkedBodyBesideALengthReachesTheAPIAsTheBridgeReadIt(t *testing.T) {
	// The server's goroutine sends what the API read before it answers.
	forwarded := make(chan string, 1)
	api := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Error(err)
		}
		// The body, its length and any Content-Length field left beside it.
		forwarded <- string(body) + " " + strconv.FormatInt(request.ContentLength, 10) + " " + strings.Join(request.Header.Values("Content-Length"), ",")
		response.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(newTestHandler(fstest.MapFS{}, api, time.Now()))
	defer server.Close()

	head := "POST /api/v1/paths/query HTTP/1.1\r\nHost: " + testHost + "\r\n" + SessionHeader + ": session\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\nContent-Length: 2\r\n\r\n"
	oversized := `{"cursor":"` + strings.Repeat("c", maxShapedBody) + `"}`
	for _, test := range []struct {
		name, body string
		want       int
	}{
		{name: "within the limit", body: "2\r\n{}\r\n0\r\n\r\n", want: http.StatusNoContent},
		{name: "over the limit", body: strconv.FormatInt(int64(len(oversized)), 16) + "\r\n" + oversized + "\r\n0\r\n\r\n", want: http.StatusMethodNotAllowed},
	} {
		t.Run(test.name, func(t *testing.T) {
			connection, err := net.Dial("tcp", server.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			if _, err := io.WriteString(connection, head+test.body); err != nil {
				t.Fatal(err)
			}
			response, err := http.ReadResponse(bufio.NewReader(connection), nil)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()

			if response.StatusCode != test.want {
				t.Fatalf("status %d, want %d", response.StatusCode, test.want)
			}
			var read []string
			select {
			case body := <-forwarded:
				read = append(read, body)
			default:
			}
			want := []string{"{} 2 "}
			if test.want != http.StatusNoContent {
				want = nil
			}
			if !slices.Equal(read, want) {
				t.Fatalf("the API read %q, want %q", read, want)
			}
		})
	}
}

func newTestHandler(assets fs.FS, api http.Handler, now time.Time) http.Handler {
	return newHandler(assets, api, testHosts(), "", "bootstrap", "session", now.Add(time.Minute), func() time.Time { return now }, true)
}

func exchange(t *testing.T, handler http.Handler, bootstrap string) *httptest.ResponseRecorder {
	t.Helper()

	request := newOriginRequest(http.MethodPost, testHost, "/ui/session", bytes.NewBufferString(`{"bootstrap":"`+bootstrap+`"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://"+testHost)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	return response
}

func assertSecurityHeaders(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()

	if response.Header().Get("Content-Security-Policy") != baseContentSecurityPolicy {
		t.Fatalf("CSP = %q", response.Header().Get("Content-Security-Policy"))
	}
	assertCommonSecurityHeaders(t, response)
}

func assertDocumentNonce(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()

	nonce := assertCSPNonce(t, response.Header().Get("Content-Security-Policy"))
	want := `content="` + nonce + `"`
	if !strings.Contains(response.Body.String(), want) {
		t.Fatalf("HTML does not contain CSP nonce %q: %s", nonce, response.Body.String())
	}
	if strings.Contains(response.Body.String(), cspNoncePlaceholder) {
		t.Fatalf("HTML contains nonce placeholder: %s", response.Body.String())
	}
	assertCommonSecurityHeaders(t, response)

	return nonce
}

func assertCSPNonce(t *testing.T, policy string) string {
	t.Helper()

	const prefix = "style-src 'self' 'nonce-"
	start := strings.Index(policy, prefix)
	if start < 0 {
		t.Fatalf("CSP lacks style nonce: %q", policy)
	}
	start += len(prefix)
	end := strings.Index(policy[start:], "'")
	if end < 0 {
		t.Fatalf("CSP has unterminated style nonce: %q", policy)
	}
	nonce := policy[start : start+end]
	if len(nonce) != 43 {
		t.Fatalf("CSP nonce length = %d: %q", len(nonce), nonce)
	}
	want := strings.Replace(baseContentSecurityPolicy, "style-src 'self'", prefix+nonce+"'", 1)
	if policy != want {
		t.Fatalf("CSP = %q, want %q", policy, want)
	}

	return nonce
}

func assertCommonSecurityHeaders(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()

	if response.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q", response.Header().Get("Referrer-Policy"))
	}
	if response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", response.Header().Get("X-Content-Type-Options"))
	}
}

// TestBridgeV1CasesMatchTheProxy runs the api/v1 requests, and the old-route
// requests, that the bridge and ui/proxy-policy.mjs must agree on through the
// whole handler.
func TestBridgeV1CasesMatchTheProxy(t *testing.T) {
	raw, err := os.ReadFile("../../ui/bridge-v1-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Admitted  []bridgeCase `json:"admitted"`
		Refused   []bridgeCase `json:"refused"`
		OldRoutes struct {
			Admitted []bridgeCase `json:"admitted"`
			Refused  []bridgeCase `json:"refused"`
		} `json:"old_routes"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}

	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	bridge := newTestHandler(fstest.MapFS{}, api, time.Now())
	// status is what the bridge answers one raw request, or 400 when net/http
	// cannot read it, as its server would answer. A refusal of the bridge's
	// own must carry the contract's error envelope.
	status := func(test bridgeCase) int {
		t.Helper()
		if test.Request == "" {
			t.Fatalf("a case names no request: %s", test)
		}
		wire := test.Request + " HTTP/1.1\r\nHost: " + testHost + "\r\n" + SessionHeader + ": session\r\n"
		if test.ContentType != nil {
			wire += "Content-Type: " + *test.ContentType + "\r\n"
		}
		for _, line := range test.Headers {
			wire += line + "\r\n"
		}
		if test.Body != nil {
			body := *test.Body + strings.Repeat(" ", test.BodyPadding)
			wire += "Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body
		} else {
			wire += "\r\n"
		}
		request, err := http.ReadRequest(bufio.NewReader(strings.NewReader(wire)))
		if err != nil {
			return http.StatusBadRequest
		}
		response := httptest.NewRecorder()
		bridge.ServeHTTP(response, request)
		if response.Code != http.StatusNoContent {
			assertV1Refusal(t, test.String(), response.Body.Bytes())
		}
		return response.Code
	}

	reached := map[*v1Route]bool{}
	for _, test := range cases.Admitted {
		if got := status(test); got != http.StatusNoContent {
			t.Errorf("%s: status %d, want it forwarded", test, got)
		}
		method, target, _ := strings.Cut(test.Request, " ")
		if route, ok := matchV1(method, strings.SplitN(target, "?", 2)[0]); ok {
			reached[route] = true
		}
	}
	for _, test := range cases.OldRoutes.Admitted {
		if got := status(test); got != http.StatusNoContent {
			t.Errorf("%s: status %d, want it forwarded", test, got)
		}
	}
	for _, test := range append(cases.Refused, cases.OldRoutes.Refused...) {
		if test.RequireRoute {
			method, target, _ := strings.Cut(test.Request, " ")
			if _, ok := matchV1(method, strings.SplitN(target, "?", 2)[0]); !ok {
				t.Errorf("%s: want a matching route before testing refusal", test)
			}
		}
		if got := status(test); got != http.StatusMethodNotAllowed && got != http.StatusBadRequest {
			t.Errorf("%s: status %d, want it refused", test, got)
		}
	}
	for index := range v1Routes {
		if route := &v1Routes[index]; !reached[route] {
			t.Errorf("%s %s: no admitted case reaches it", route.method, route.pattern)
		}
	}
}

// bridgeCase is one request of ui/bridge-v1-cases.json: "METHOD target", or
// an object that adds request headers and a body. BodyPadding appends spaces
// to the body on the wire. RequireRoute makes a refusal test exercise a route
// that exists.
type bridgeCase struct {
	Request      string   `json:"request"`
	ContentType  *string  `json:"content_type"`
	Headers      []string `json:"headers"`
	Body         *string  `json:"body"`
	BodyPadding  int      `json:"body_padding"`
	RequireRoute bool     `json:"require_route"`
}

func (test *bridgeCase) UnmarshalJSON(data []byte) error {
	if bytes.HasPrefix(data, []byte(`"`)) {
		*test = bridgeCase{}
		return json.Unmarshal(data, &test.Request)
	}

	type plain bridgeCase
	return json.Unmarshal(data, (*plain)(test))
}

func (test bridgeCase) String() string {
	text := test.Request
	if test.ContentType != nil {
		text += " [Content-Type: " + *test.ContentType + "]"
	}
	for _, line := range test.Headers {
		text += " [" + line + "]"
	}
	if test.Body != nil {
		text += " " + strconv.Quote(*test.Body)
	}

	if test.BodyPadding > 0 {
		text += fmt.Sprintf(" [%d trailing spaces]", test.BodyPadding)
	}

	return text
}

// assertV1Refusal checks that a refusal body is the contract's error envelope:
// INVALID_REQUEST, a string message, empty details, and request_id present
// and null.
func assertV1Refusal(t *testing.T, line string, body []byte) {
	t.Helper()

	var envelope struct {
		Error map[string]json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Errorf("%s: body %s: %v", line, body, err)
		return
	}
	if code := string(envelope.Error["code"]); code != `"INVALID_REQUEST"` {
		t.Errorf("%s: code %s", line, code)
	}
	var message string
	if raw, ok := envelope.Error["message"]; !ok || !bytes.HasPrefix(raw, []byte(`"`)) || json.Unmarshal(raw, &message) != nil {
		t.Errorf("%s: message %s, want a string", line, raw)
	}
	if details := string(envelope.Error["details"]); details != "{}" {
		t.Errorf("%s: details %s", line, details)
	}
	if requestID, ok := envelope.Error["request_id"]; !ok || string(requestID) != "null" {
		t.Errorf("%s: request_id %s, present %t, want null", line, requestID, ok)
	}
}
