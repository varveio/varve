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
		{"session token", http.MethodPost, "/ui/session", "gzip", large},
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

func TestAnswersUnderABasePathAreGzippedExceptTheSession(t *testing.T) {
	body := `{"items":[` + strings.Repeat(`{"path":"runs/42/results/"},`, 200) + `{}]}`
	handler := compressHandlerUnder("/demo", body)

	for _, target := range []string{"/demo/api/v1/storage", "/demo/assets/app.js"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, compressRequest(http.MethodGet, target, "gzip"))

		if response.Code != http.StatusOK || response.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s: status = %d encoding = %q", target, response.Code, response.Header().Get("Content-Encoding"))
		}
		if got := gunzip(t, response); got != body {
			t.Fatalf("%s: body changed through gzip", target)
		}
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, compressRequest(http.MethodPost, "/demo/ui/session", "gzip"))
	if encoding := response.Header().Get("Content-Encoding"); encoding != "" {
		t.Fatalf("session answer: Content-Encoding = %q, want none (status %d)", encoding, response.Code)
	}
}
