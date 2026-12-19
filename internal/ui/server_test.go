// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestRunPrintsOnceSurvivesBrowserFailureAndStopsOnContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var output bytes.Buffer
	var launchPath, launchURL string
	openCalls := 0

	err := run(ctx, nil, &output, Options{}, runtimeDependencies{
		listen: net.Listen,
		open: func(path string) error {
			openCalls++
			launchPath = path
			launchURL = readBrowserLaunchURL(t, path).String()
			if runtime.GOOS != "windows" {
				for name, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
					info, err := os.Stat(name)
					if err != nil {
						t.Fatal(err)
					}
					if got := info.Mode().Perm(); got != want {
						t.Errorf("mode of %q = %04o, want %04o", name, got, want)
					}
				}
			}
			cancel()

			return errors.New("launcher unavailable")
		},
		now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if openCalls != 1 {
		t.Fatalf("browser calls = %d", openCalls)
	}
	for _, path := range []string{launchPath, filepath.Dir(launchPath)} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stat %q after run = %v, want not exist", path, err)
		}
	}
	if strings.Count(output.String(), launchURL+"\n") != 1 || strings.Count(output.String(), "/#bootstrap=") != 1 {
		t.Fatalf("expected exactly one launch URL in stderr, got %q", output.String())
	}
	if !strings.Contains(output.String(), "could not open browser") {
		t.Fatalf("browser failure not reported: %q", output.String())
	}
}

func TestRunCreatesVisibleLaunchDirectoryInLinuxHome(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux launch directory policy")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var launchPath string

	err := run(ctx, nil, io.Discard, Options{}, runtimeDependencies{
		listen: net.Listen,
		open: func(path string) error {
			launchPath = path
			return nil
		},
		now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if launchPath == "" {
		t.Fatal("browser opener was not called")
	}

	dir := filepath.Dir(launchPath)
	if filepath.Dir(dir) != home || strings.HasPrefix(filepath.Base(dir), ".") {
		t.Fatalf("launch directory = %q, want a non-hidden child of %q", dir, home)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %q after run = %v, want not exist", dir, err)
	}
}

func readBrowserLaunchURL(t *testing.T, path string) *url.URL {
	t.Helper()
	if !filepath.IsAbs(path) {
		t.Fatalf("browser target is not an absolute file path: %q", path)
	}
	page, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, script, found := strings.Cut(string(page), "<script>window.location.replace(")
	address, _, closed := strings.Cut(script, ");</script>")
	var launchURL string
	if !found || !closed || json.Unmarshal([]byte(address), &launchURL) != nil {
		t.Fatal("launch page lacks a JavaScript redirect with a quoted URL")
	}
	parsed, err := url.Parse(launchURL)
	if err != nil || parsed.Scheme != "http" {
		t.Fatalf("invalid launch URL in file: %v", err)
	}
	token, found := strings.CutPrefix(parsed.Fragment, "bootstrap=")
	if !found || token == "" || strings.Contains(path, token) {
		t.Fatal("expected a bootstrap token in the launch page only")
	}
	return parsed
}

func TestRunLoopbackListenerEnforcesAllowedHostsAndSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var listenerAddress string
	const authority = "varve.example:8080"
	const second = "second.example"
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	webClient := &http.Client{Transport: transport, Timeout: 5 * time.Second}

	api := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})
	err := run(ctx, api, io.Discard, Options{ListenAddress: "127.0.0.1:0", AllowedHosts: []string{authority, second}}, runtimeDependencies{
		listen: func(network, address string) (net.Listener, error) {
			if network != "tcp" || address != "127.0.0.1:0" {
				t.Fatalf("listen(%q, %q)", network, address)
			}
			listener, err := net.Listen(network, address)
			if err == nil {
				_, port, _ := net.SplitHostPort(listener.Addr().String())
				listenerAddress = net.JoinHostPort("127.0.0.1", port)
			}
			return listener, err
		},
		open: func(path string) error {
			defer cancel()
			parsed := readBrowserLaunchURL(t, path)
			if parsed.Host != authority {
				t.Fatalf("launch host = %q, want %q", parsed.Host, authority)
			}

			request := func(method, path, host, origin, token, body string, want int) []byte {
				t.Helper()
				req, err := http.NewRequestWithContext(ctx, method, "http://"+listenerAddress+path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Host = host
				if origin != "" {
					req.Header.Set("Origin", origin)
				}
				req.Header.Set(SessionHeader, token)
				req.Header.Set("Content-Type", "application/json")
				response, err := webClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				data, err := io.ReadAll(response.Body)
				if err != nil || response.StatusCode != want {
					t.Fatalf("%s %s host=%q origin=%q: status=%d body=%s error=%v", method, path, host, origin, response.StatusCode, data, err)
				}
				return data
			}

			_, port, err := net.SplitHostPort(listenerAddress)
			if err != nil {
				t.Fatal(err)
			}
			secondHost := net.JoinHostPort(second, port)
			origin := "http://" + authority
			request(http.MethodGet, "/ui/config", authority, origin, "", "", http.StatusOK)
			request(http.MethodGet, "/", secondHost, "https://"+secondHost, "", "", http.StatusOK)
			request(http.MethodGet, "/ui/config", secondHost, origin, "", "", http.StatusForbidden)
			request(http.MethodGet, "/ui/config", "foreign.example:8080", "", "", "", http.StatusForbidden)
			request(http.MethodGet, "/ui/config", authority, "http://foreign.example:8080", "", "", http.StatusForbidden)
			request(http.MethodGet, "/api/v1/record", authority, origin, "", "", http.StatusUnauthorized)

			bootstrap := strings.TrimPrefix(parsed.Fragment, "bootstrap=")
			body := `{"bootstrap":"` + bootstrap + `"}`
			data := request(http.MethodPost, "/ui/session", authority, origin, "", body, http.StatusOK)
			var session struct {
				Token string `json:"token"`
			}
			if err := json.Unmarshal(data, &session); err != nil || session.Token == "" || session.Token == bootstrap {
				t.Fatalf("session = %s, error = %v", data, err)
			}
			request(http.MethodPost, "/ui/session", authority, origin, "", body, http.StatusUnauthorized)
			request(http.MethodGet, "/api/v1/record", secondHost, "http://"+secondHost, session.Token, "", http.StatusNoContent)
			request(http.MethodGet, "/api/filesystems", authority, origin, session.Token, "", http.StatusMethodNotAllowed)
			return nil
		},
		now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRunPinsHostWithAndWithoutAuth(t *testing.T) {
	for _, mode := range []struct {
		name   string
		noAuth bool
	}{
		{name: "default"},
		{name: "insecure-no-auth", noAuth: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
			var bound string
			options := Options{ListenAddress: "127.0.0.1:0", NoAuth: mode.noAuth}
			err := run(ctx, http.NotFoundHandler(), io.Discard, options, runtimeDependencies{
				listen: func(network, address string) (net.Listener, error) {
					listener, err := net.Listen(network, address)
					if err == nil {
						bound = listener.Addr().String()
					}
					return listener, err
				},
				open: func(string) error {
					defer cancel()
					defer client.CloseIdleConnections()
					_, port, err := net.SplitHostPort(bound)
					if err != nil {
						t.Fatal(err)
					}
					for _, target := range []string{"/", "/api/v1/record"} {
						for _, host := range []string{bound, "localhost:" + port, "foreign.example:" + port} {
							req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+bound+target, nil)
							if err != nil {
								t.Fatal(err)
							}
							req.Host = host
							req.Header.Set("Origin", "http://"+host)
							response, err := client.Do(req)
							if err != nil {
								t.Fatal(err)
							}
							response.Body.Close()

							want := http.StatusOK
							if strings.HasPrefix(host, "foreign.example:") {
								want = http.StatusForbidden
							} else if target == "/api/v1/record" {
								want = http.StatusUnauthorized
								if mode.noAuth {
									want = http.StatusNotFound
								}
							}
							if response.StatusCode != want {
								t.Errorf("%s Host=%q: status=%d, want %d", target, host, response.StatusCode, want)
							}
						}
					}
					req, err := http.NewRequestWithContext(ctx, http.MethodOptions, "http://"+bound, nil)
					if err != nil {
						t.Fatal(err)
					}
					req.URL.Path = "*"
					req.Host = "foreign.example:" + port
					response, err := client.Do(req)
					if err != nil {
						t.Fatal(err)
					}
					response.Body.Close()
					if response.StatusCode != http.StatusForbidden {
						t.Errorf("OPTIONS * with a foreign Host: status=%d, want 403", response.StatusCode)
					}
					return nil
				},
				now: time.Now,
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRunNoOpenSkipsBrowser(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	openCalls := 0

	err := run(ctx, nil, &bytes.Buffer{}, Options{NoOpen: true}, runtimeDependencies{
		listen: net.Listen,
		open: func(string) error {
			openCalls++
			return nil
		},
		now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if openCalls != 0 {
		t.Fatalf("browser calls = %d", openCalls)
	}
}

func TestRunNoAuthPrintsBareURLAndWarning(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer

	err := run(ctx, nil, &output, Options{NoOpen: true, NoAuth: true}, runtimeDependencies{
		listen: net.Listen,
		open:   func(string) error { return nil },
		now:    time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "http://127.0.0.1:") || strings.Contains(output.String(), "#bootstrap=") || !strings.Contains(output.String(), "Any process able to reach this listener can do all the UI does") || strings.Contains(output.String(), "DNS rebinding") {
		t.Fatalf("stderr = %q", output.String())
	}
}

// TestRunNoAuthReadOnlyWarnsOfReads warns, for a read-only record served
// without authentication, of what is read and not of what is changed.
func TestRunNoAuthReadOnlyWarnsOfReads(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer

	err := run(ctx, readOnlyStub{http.NotFoundHandler()}, &output, Options{NoOpen: true, NoAuth: true, ReadOnly: true}, runtimeDependencies{
		listen: net.Listen,
		open:   func(string) error { return nil },
		now:    time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "can read everything the record holds") || strings.Contains(output.String(), "change the record") {
		t.Fatalf("stderr = %q", output.String())
	}
}

// TestRunDefaultListenFallsBackWhenDefaultPortIsTaken binds another port
// when the default one is taken, and says so once it serves, not when it
// binds: a start refused between the two has used no other port.
func TestRunDefaultListenFallsBackWhenDefaultPortIsTaken(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	var addresses []string

	listener, err := listen(ctx, &output, Options{NoOpen: true}, runtimeDependencies{
		listen: func(network, address string) (net.Listener, error) {
			addresses = append(addresses, address)
			if address == DefaultListenAddress {
				return nil, errors.New("address already in use")
			}

			return net.Listen(network, address)
		},
		open: func(string) error { return nil },
		now:  time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatalf("stderr once bound = %q, want nothing until it serves", output.String())
	}
	if err := listener.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Join(addresses, ",") != DefaultListenAddress+","+fallbackListenAddress {
		t.Fatalf("listen addresses = %q", addresses)
	}
	if !strings.Contains(output.String(), "cannot listen on 127.0.0.1:7400") || strings.Contains(output.String(), "http://127.0.0.1:7400/") {
		t.Fatalf("stderr = %q", output.String())
	}
}

func TestRunExplicitListenDoesNotFallBack(t *testing.T) {
	var addresses []string

	err := run(context.Background(), nil, io.Discard, Options{ListenAddress: "127.0.0.1:7401", NoOpen: true}, runtimeDependencies{
		listen: func(network, address string) (net.Listener, error) {
			addresses = append(addresses, address)
			return nil, errors.New("address already in use")
		},
		open: func(string) error { return nil },
		now:  time.Now,
	})
	if err == nil || !strings.Contains(err.Error(), "listen for UI") {
		t.Fatalf("error = %v", err)
	}
	if strings.Join(addresses, ",") != "127.0.0.1:7401" {
		t.Fatalf("listen addresses = %q", addresses)
	}
}

// TestRunBridgesTheV1PathRoute serves the v1 API over a record with
// one Filesystem: the bridge passes its v1 path route with a session and
// not without one, refuses another v1 route, and a request it passes is
// not marked local.
func TestRunBridgesTheV1PathRoute(t *testing.T) {
	restore := localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	})
	defer restore()
	backend, closeClient, err := service.OpenBackend(context.Background(), service.Home(t.TempDir()), "1")
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient()
	slug := "work"
	created, err := backend.Service.AddFilesystem(context.Background(), storage.NewFilesystem{Folder: testtemp.ResolvedDir(t), Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}

	marks := make(chan bool, 1)
	handler := service.NewAPIHandler(backend)
	probe := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		marks <- apiclient.IsLocal(request.Context())
		handler.ServeHTTP(response, request)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	webClient := &http.Client{Transport: transport, Timeout: 5 * time.Second}

	err = run(ctx, probe, io.Discard, Options{ListenAddress: "127.0.0.1:0"}, runtimeDependencies{
		listen: net.Listen,
		open: func(path string) error {
			defer cancel()
			launch := readBrowserLaunchURL(t, path)
			request := func(method, path, token, body string, want int) []byte {
				t.Helper()
				req, err := http.NewRequestWithContext(ctx, method, "http://"+launch.Host+path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set(SessionHeader, token)
				req.Header.Set("Content-Type", "application/json")
				response, err := webClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				data, err := io.ReadAll(response.Body)
				if err != nil || response.StatusCode != want {
					t.Fatalf("%s %s: status=%d body=%s error=%v", method, path, response.StatusCode, data, err)
				}
				return data
			}

			request(http.MethodGet, "/api/v1/storage/work/path?path=", "", "", http.StatusUnauthorized)
			data := request(http.MethodPost, "/ui/session", "", `{"bootstrap":"`+strings.TrimPrefix(launch.Fragment, "bootstrap=")+`"}`, http.StatusOK)
			var session struct {
				Token string `json:"token"`
			}
			if err := json.Unmarshal(data, &session); err != nil || session.Token == "" {
				t.Fatalf("session = %s, error = %v", data, err)
			}

			data = request(http.MethodGet, "/api/v1/storage/work/path?path=", session.Token, "", http.StatusOK)
			var root apiv1.Path
			if err := json.Unmarshal(data, &root); err != nil || root.StorageID != created.Resource.ID().String() || root.Path != "" {
				t.Fatalf("root = %s, error = %v", data, err)
			}
			if <-marks {
				t.Error("a request through the browser's server is marked local")
			}
			request(http.MethodDelete, "/api/v1/storage/work/path?path=atlas", session.Token, "", http.StatusMethodNotAllowed)
			request(http.MethodHead, "/api/v1/storage/work/path?path=", session.Token, "", http.StatusMethodNotAllowed)
			return nil
		},
		now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-marks:
		t.Error("the bridge passed a request it refuses")
	default:
	}
}

// readOnlyStub is an API handler that says it answers only reads.
type readOnlyStub struct {
	http.Handler
}

func (readOnlyStub) ReadOnly() bool {
	return true
}

// TestRunRefusesAReadOnlyServerOverAnAPIThatWrites asks for a read-only
// browser server over an API handler that does not say it is read-only:
// it is refused before it serves or prints anything, since its bridge
// would let every write through, the handler is never called, and its
// address is released.
func TestRunRefusesAReadOnlyServerOverAnAPIThatWrites(t *testing.T) {
	var bound net.Listener
	var called atomic.Int32
	api := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called.Add(1) })
	var output bytes.Buffer
	err := run(t.Context(), api, &output, Options{ListenAddress: "127.0.0.1:0", NoOpen: true, NoAuth: true, ReadOnly: true}, runtimeDependencies{
		listen: func(network, address string) (net.Listener, error) {
			listener, err := net.Listen(network, address)
			if err != nil {
				t.Errorf("listen on %s: %v", address, err)
			}
			bound = listener
			return listener, err
		},
		open: func(string) error { return nil },
		now:  time.Now,
	})
	if bound == nil {
		t.Fatalf("run = %v without binding; want the bind to succeed", err)
	}
	if err == nil || err.Error() != "a read-only browser server needs an API handler that is read-only" || output.Len() != 0 {
		t.Fatalf("run = %v, printed %q; want the refusal of an API that writes, before serving", err, output.String())
	}
	if _, err := bound.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("accept on the bound address = %v, want it released", err)
	}
	if n := called.Load(); n != 0 {
		t.Errorf("the API handler was called %d times", n)
	}
}
