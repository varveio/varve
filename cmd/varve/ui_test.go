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
	"sync"
	"testing"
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

			ctx, cancel := untilTestDeadline(t)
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
				t.Error("UI did not print its address before the test's deadline")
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

// TestUIVerboseLogsInventoryReads serves the local record with ui -v,
// writable and read-only, and reads a Filesystem's contents from its
// inventory in use: the read's diagnostic reaches standard error, as it
// does under serve -v.
func TestUIVerboseLogsInventoryReads(t *testing.T) {
	scratch := t.TempDir()
	home := filepath.Join(scratch, "home")
	work := filepath.Join(scratch, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("atlas\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"storage", "add", work, "--slug", "work"}, {"inventory", "create", "work"}} {
		if output, err := varveProcess(t, home, args).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, output)
		}
	}
	t.Setenv("VARVE_HOME", home)
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_TOKEN", "")
	t.Setenv("VARVE_TOKEN_FILE", "")

	for _, mode := range [][]string{nil, {"--read-only"}} {
		t.Run(strings.Join(append([]string{"ui"}, mode...), " "), func(t *testing.T) {
			ctx, cancel := untilTestDeadline(t)
			defer cancel()
			stderr := &logOutput{launch: make(chan string, 1)}
			done := make(chan error, 1)
			go func() {
				root := newRoot(io.Discard, stderr, cancel)
				root.SetArgs(append([]string{"ui", "-v", "--listen", "127.0.0.1:0", "--no-open", "--insecure-no-auth"}, mode...))
				done <- root.ExecuteContext(ctx)
			}()
			var launch string
			select {
			case launch = <-stderr.launch:
			case err := <-done:
				t.Fatalf("UI exited before serving: %v", err)
			case <-ctx.Done():
				t.Fatalf("UI did not print its address before the test's deadline, stderr %q", stderr.String())
			}

			origin := strings.TrimSuffix(launch, "/")
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1/storage/work/entries", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Origin", origin)
			req.Header.Set("X-Varve-UI-Session", "browser-session")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
			if res.StatusCode != http.StatusOK || !strings.Contains(string(body), `"source":"inventory"`) {
				t.Fatalf("GET entries: status %d, body %s", res.StatusCode, body)
			}
			if logged := stderr.String(); !strings.Contains(logged, `msg="Swath listing"`) {
				t.Errorf("standard error has no diagnostic of the inventory read:\n%s", logged)
			}
		})
	}
}

// logOutput is a standard error that passes the UI's launch address to
// launch and keeps everything written to it.
type logOutput struct {
	launch chan string
	mu     sync.Mutex
	text   strings.Builder
}

func (output *logOutput) Write(p []byte) (int, error) {
	if line := strings.TrimSpace(string(p)); strings.HasPrefix(line, "http://") {
		output.launch <- line
	}
	output.mu.Lock()
	defer output.mu.Unlock()
	return output.text.Write(p)
}

func (output *logOutput) String() string {
	output.mu.Lock()
	defer output.mu.Unlock()
	return output.text.String()
}
