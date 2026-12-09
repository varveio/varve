package ui

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// compressHandler answers /api/v1/storage with body as JSON, and serves one
// script asset of the same body.
func compressHandler(body string) http.Handler {
	return compressHandlerUnder("", body)
}

// compressHandlerUnder is compressHandler under a base path.
func compressHandlerUnder(basePath, body string) http.Handler {
	api := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(response, body)
	})
	assets := fstest.MapFS{"assets/app.js": {Data: []byte(body)}}
	return newHandler(assets, api, testHosts(), basePath, "", "", time.Now(), time.Now, false)
}

func compressRequest(method, target, acceptEncoding string) *http.Request {
	request := newOriginRequest(method, testHost, target, nil)
	if acceptEncoding != "" {
		request.Header.Set("Accept-Encoding", acceptEncoding)
	}
	return request
}

func gunzip(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	reader, err := gzip.NewReader(response.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return string(data)
}

func TestLargeAnswersAreGzippedWhenAccepted(t *testing.T) {
	body := `{"items":[` + strings.Repeat(`{"path":"runs/42/results/"},`, 200) + `{}]}`
	handler := compressHandler(body)

	for _, target := range []string{"/api/v1/storage", "/assets/app.js"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, compressRequest(http.MethodGet, target, "br, gzip;q=0.8"))

		if response.Code != http.StatusOK || response.Header().Get("Content-Encoding") != "gzip" || response.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatalf("%s: status = %d encoding = %q vary = %q", target, response.Code, response.Header().Get("Content-Encoding"), response.Header().Get("Vary"))
		}
		if response.Body.Len() >= len(body) {
			t.Fatalf("%s: compressed %d bytes of %d", target, response.Body.Len(), len(body))
		}
		if got := gunzip(t, response); got != body {
			t.Fatalf("%s: body changed through gzip", target)
		}
	}
}

func TestAnswersPassThroughUncompressed(t *testing.T) {
	large := `{"items":[` + strings.Repeat(`{"path":"runs/42/"},`, 200) + `{}]}`
	cases := []struct {
		name, method, target, acceptEncoding, body string
	}{
		{"no Accept-Encoding", http.MethodGet, "/api/v1/storage", "", large},
		{"gzip refused", http.MethodGet, "/api/v1/storage", "gzip;q=0, identity", large},
		{"short answer", http.MethodGet, "/api/v1/storage", "gzip", `{"items":[]}`},
		{"HEAD", http.MethodHead, "/assets/app.js", "gzip", large},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			compressHandler(test.body).ServeHTTP(response, compressRequest(test.method, test.target, test.acceptEncoding))

			if encoding := response.Header().Get("Content-Encoding"); encoding != "" {
				t.Fatalf("Content-Encoding = %q, want none (status %d)", encoding, response.Code)
			}
			if test.method == http.MethodGet && response.Body.String() != test.body {
				t.Fatalf("body = %q, want it unchanged", response.Body.String())
			}
		})
	}
}

func TestAnswersUnderABasePathAreGzipped(t *testing.T) {
	body := `{"items":[` + strings.Repeat(`{"path":"runs/42/results/"},`, 200) + `{}]}`
	handler := compressHandlerUnder("/demo", body)

	for _, target := range []string{"/demo/api/v1/storage", "/demo/assets/app.js"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, compressRequest(http.MethodGet, target, "gzip"))

		if response.Code != http.StatusOK || response.Header().Get("Content-Encoding") != "gzip" || response.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatalf("%s: status = %d encoding = %q vary = %q", target, response.Code, response.Header().Get("Content-Encoding"), response.Header().Get("Vary"))
		}
		// Gzipped once: one pass gives the answer back.
		if got := gunzip(t, response); got != body {
			t.Fatalf("%s: body changed through gzip", target)
		}
	}
}

// sessionExchange posts the launch token to target, as the page does, on a
// new handler under basePath whose session token is token.
func sessionExchange(basePath, target, token string) *httptest.ResponseRecorder {
	now := time.Now()
	handler := newHandler(fstest.MapFS{}, http.NotFoundHandler(), testHosts(), basePath, "bootstrap", token, now.Add(time.Minute), func() time.Time { return now }, true)

	request := newOriginRequest(http.MethodPost, testHost, target, strings.NewReader(`{"bootstrap":"bootstrap"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept-Encoding", "gzip")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	return response
}

func TestSessionAnswerIsNeverCompressed(t *testing.T) {
	// An answer under the compressor's minimum size is never compressed, so
	// a short one proves nothing: this token makes the answer several times
	// that size, and compressible.
	token := strings.Repeat("session-token-", 400)

	for _, test := range []struct{ basePath, target string }{
		{"", "/ui/session"},
		{"", "/ui/session?view=paths"},
		{"/demo", "/demo/ui/session"},
		{"/demo", "/demo/ui/session?view=paths"},
	} {
		response := sessionExchange(test.basePath, test.target, token)

		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"token":"`+token+`"`) {
			t.Fatalf("base %q: POST %s: status = %d, want the token as it is", test.basePath, test.target, response.Code)
		}
		if encoding, vary := response.Header().Get("Content-Encoding"), response.Header().Get("Vary"); encoding != "" || vary != "" {
			t.Fatalf("base %q: POST %s: Content-Encoding = %q Vary = %q, want neither", test.basePath, test.target, encoding, vary)
		}
	}

	// Another spelling of the route is not the route: it gives no token,
	// compressed or not.
	for _, test := range []struct{ basePath, target string }{
		{"", "/ui%2fsession"},
		{"", "/ui/%73ession"},
		{"", "//ui/session"},
		{"", "/ui/session/"},
		{"/demo", "/ui/session"},
		{"/demo", "/%64emo/ui/session"},
		{"/demo", "/DEMO/ui/session"},
		{"/demo", "/demo/ui%2fsession"},
		{"/demo", "/demo/ui/%73ession"},
		{"/demo", "/demo//ui/session"},
		{"/demo", "/demo/ui/session/"},
		{"/demo", "/demo/UI/session"},
		{"/demo", "/demo/demo/ui/session"},
	} {
		response := sessionExchange(test.basePath, test.target, token)

		if response.Code == http.StatusOK || response.Header().Get("Content-Encoding") != "" || strings.Contains(response.Body.String(), "session-token-") {
			t.Errorf("base %q: POST %s: status = %d encoding = %q, want it refused with no token", test.basePath, test.target, response.Code, response.Header().Get("Content-Encoding"))
		}
	}
}
