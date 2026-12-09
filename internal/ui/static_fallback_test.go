// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestStaticPageFallback(t *testing.T) {
	const index = `<!doctype html><meta name="csp-nonce" content="` + cspNoncePlaceholder + `"><meta name="varve-base-path" content="` + basePathPlaceholder + `"><main>Varve UI</main>`
	assets := fstest.MapFS{"index.html": {Data: []byte(index)}}
	handler := newTestHandler(assets, http.NotFoundHandler(), time.Now())

	for _, test := range []struct {
		method, path string
		status       int
		document     bool
	}{
		{http.MethodGet, "/nope/x", http.StatusNotFound, true},
		{http.MethodGet, "/nope", http.StatusNotFound, true},
		{http.MethodHead, "/nope/x", http.StatusNotFound, true},
		{http.MethodGet, "/assets/missing.js", http.StatusNotFound, false},
		{http.MethodGet, "/favicon.png", http.StatusNotFound, false},
		{http.MethodGet, "/nope//x", http.StatusNotFound, false},
		{http.MethodGet, "/settings", http.StatusOK, true},
	} {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, newOriginRequest(test.method, testHost, test.path, nil))

			if response.Code != test.status {
				t.Fatalf("status = %d, want %d", response.Code, test.status)
			}
			if !test.document {
				if got := response.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
					t.Errorf("Content-Type = %q, want text/plain; charset=utf-8", got)
				}
				if got := response.Body.String(); got != "404 page not found\n" {
					t.Errorf("body = %q, want plain 404", got)
				}
				return
			}

			if got := response.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Fatalf("Content-Type = %q, want text/html; charset=utf-8", got)
			}
			if got := response.Header().Get("Cache-Control"); got != "no-cache" {
				t.Errorf("Cache-Control = %q, want no-cache", got)
			}

			nonce := assertCSPNonce(t, response.Header().Get("Content-Security-Policy"))
			wantBody := ""
			if test.method == http.MethodGet {
				wantBody = strings.Replace(strings.Replace(index, cspNoncePlaceholder, nonce, 1), basePathPlaceholder, "", 1)
			}
			if got := response.Body.String(); got != wantBody {
				t.Errorf("body = %q, want %q", got, wantBody)
			}
		})
	}
}
