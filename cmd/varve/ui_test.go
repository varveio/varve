// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUIUsesSelectedEndpoint(t *testing.T) {
	for _, selection := range []string{"environment", "flag"} {
		t.Run(selection, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("VARVE_HOME", home)
			t.Setenv("VARVE_TOKEN", "environment-token")
			t.Setenv("VARVE_TOKEN_FILE", "")
			t.Setenv("VARVE_ENDPOINT", "http://127.0.0.1:1")

			token := "environment-token"
			args := []string{"ui", "--listen", "127.0.0.1:0", "--no-open", "--insecure-no-auth"}
			if selection == "flag" {
				token = "file-token"
				file := filepath.Join(t.TempDir(), "token")
				if err := os.WriteFile(file, []byte(token), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--token-file", file)
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet ||
					r.Header.Get("Authorization") != "Bearer "+token ||
					r.Header.Get("Origin") != "" || r.Header.Get("X-Varve-UI-Session") != "" || r.Header.Get("Cookie") != "" {
					t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.RequestURI())
				}
				w.Header().Set("Set-Cookie", "upstream=1")
				switch r.URL.RequestURI() {
				case "/api/v1/record":
					fmt.Fprint(w, `{"server":"selected"}`)
				case "/api/v1/machines?limit=1":
					http.Redirect(w, r, "/unexpected-redirect", http.StatusTemporaryRedirect)
				case "/api/v1/machines?limit=2":
					w.WriteHeader(http.StatusUnauthorized)
					fmt.Fprint(w, `{"error":{"code":"UNAUTHORIZED","message":"token rejected","details":{},"request_id":null}}`)
				default:
					t.Errorf("unexpected upstream route %s", r.URL.RequestURI())
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer upstream.Close()

			if selection == "flag" {
				args = append(args, "--endpoint", upstream.URL)
			} else {
				t.Setenv("VARVE_ENDPOINT", upstream.URL)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			output := make(uiLaunchOutput, 1)
			done := make(chan error, 1)
			go func() {
				root := newRoot(io.Discard, output, cancel)
				root.SetArgs(args)
				done <- root.ExecuteContext(ctx)
			}()
			select {
			case launch := <-output:
				assertRemoteUI(t, ctx, launch)
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			case err := <-done:
				t.Errorf("UI exited before serving: %v", err)
			case <-ctx.Done():
				t.Error(ctx.Err())
				<-done
			}

			entries, err := os.ReadDir(home)
			if err != nil || len(entries) != 0 {
				t.Errorf("VARVE_HOME contains %v, read error: %v", entries, err)
			}
		})
	}
}

type uiLaunchOutput chan string

func (output uiLaunchOutput) Write(p []byte) (int, error) {
	if line := strings.TrimSpace(string(p)); strings.HasPrefix(line, "http://") {
		output <- line
	}
	return len(p), nil
}

func assertRemoteUI(t *testing.T, ctx context.Context, launch string) {
	t.Helper()
	origin := strings.TrimSuffix(launch, "/")
	for _, check := range []struct {
		path, host, origin string
		status             int
		body               string
	}{
		{"/api/v1/record", "", origin, http.StatusOK, `{"server":"selected"}`},
		{"/api/v1/machines?limit=1", "", origin, http.StatusBadGateway, "UNAVAILABLE"},
		{"/api/v1/machines?limit=2", "", origin, http.StatusUnauthorized, "token rejected"},
		{"/api/v1/record", "other.example", "", http.StatusForbidden, ""},
		{"/api/v1/record", "", "https://other.example", http.StatusForbidden, ""},
		{"/api/v1/unknown", "", origin, http.StatusMethodNotAllowed, ""},
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+check.path, nil)
		if err != nil {
			t.Error(err)
			continue
		}
		req.Host = check.host
		req.Header.Set("Origin", check.origin)
		req.Header.Set("Cookie", "browser=1")
		req.Header.Set("Authorization", "Bearer browser-token")
		req.Header.Set("X-Varve-UI-Session", "browser-session")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			continue
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != check.status || !strings.Contains(string(body), check.body) ||
			res.Header.Get("Set-Cookie") != "" || res.Header.Get("Location") != "" {
			t.Errorf("GET %s (Host %q, Origin %q): status %d, body %q, read error %v", check.path, check.host, check.origin, res.StatusCode, body, err)
		}
	}
}
