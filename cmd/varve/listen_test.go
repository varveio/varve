// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/testtemp"
)

// lockedBuffer is a bytes.Buffer the server and the test may use at once.
type lockedBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (buffer *lockedBuffer) Write(data []byte) (int, error) {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return buffer.buffer.Write(data)
}

func (buffer *lockedBuffer) String() string {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return buffer.buffer.String()
}

func isolateEndpointEnvironment(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("VARVE_HOME", home)
	for _, name := range []string{"VARVE_ENDPOINT", "VARVE_TOKEN", "VARVE_TOKEN_FILE", "VARVE_ALLOW_HTTP_HOSTS", "VARVE_OUTPUT"} {
		t.Setenv(name, "")
	}

	return home
}

func TestServeRefusesAnAddressOffThisMachineBeforeBinding(t *testing.T) {
	for _, address := range []string{"0.0.0.0:0", "[::]:0", ":0", "192.168.1.5:7410", "nope.invalid:0"} {
		home := isolateEndpointEnvironment(t)
		socketPath := filepath.Join(t.TempDir(), "varve.sock")
		var stderr bytes.Buffer

		err := serve(context.Background(), cli.ServeOptions{Socket: socketPath, Listen: address, Stderr: &stderr})

		var usage *cli.UsageError
		if !errors.As(err, &usage) || !strings.Contains(err.Error(), "this machine only") {
			t.Errorf("%s: serve = %v, want a usage refusal naming this machine", address, err)
		}
		if _, err := os.Lstat(socketPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the socket was bound", address)
		}
		if entries, _ := os.ReadDir(home); len(entries) != 0 {
			t.Errorf("%s: the home was written before the refusal", address)
		}
	}
}

func TestServeListenRequiresTokenForV1Read(t *testing.T) {
	skipUnixSocket(t)
	home, _ := seedHome(t)
	t.Setenv("VARVE_HOME", string(home))
	socketPath := filepath.Join(testtemp.SocketDirectory(t), "varve.sock")
	var serverOutput lockedBuffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, cli.ServeOptions{
			Socket: socketPath,
			Listen: "127.0.0.1:0",
			Stderr: &serverOutput,
			Logger: slog.New(slog.NewTextHandler(&serverOutput, &slog.HandlerOptions{Level: slog.LevelDebug})),
		})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	announcement := regexp.MustCompile(`listening on http://(127\.0\.0\.1:\d+); token in (\S+)\n`)
	var match []string
	for deadline := time.Now().Add(10 * time.Second); match == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("serve did not announce its listener: %q", serverOutput.String())
		}
		match = announcement.FindStringSubmatch(serverOutput.String())
	}
	endpoint, tokenPath := "http://"+match[1], match[2]
	content, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	secret := strings.TrimSpace(string(content))
	waitForSocket(t, socketPath)

	remote, err := apiclient.Remote(endpoint+"/api/v1", http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := remote.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: ""}, func(_ context.Context, r *http.Request) error {
		r.Header.Set("Authorization", "Bearer "+secret)
		return nil
	})
	if err != nil || resp.JSON200 == nil || resp.JSON200.Path != "" {
		t.Fatalf("authorized read = %v, %v", resp, err)
	}

	_, err = remote.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: ""})
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.HTTPStatus() != http.StatusUnauthorized || failure.Code() != apierr.CodeUnauthorized {
		t.Fatalf("unauthorized read = %v", err)
	}
	if strings.Contains(serverOutput.String(), secret) {
		t.Error("server printed the token")
	}

}

func waitForSocket(t *testing.T, socketPath string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Lstat(socketPath); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("serve did not bind its socket")
		}
	}
}

func TestServeNamesWhyTheSocketCannotBeBound(t *testing.T) {
	skipUnixSocket(t)
	isolateEndpointEnvironment(t)
	socketPath := filepath.Join(testtemp.SocketDirectory(t), strings.Repeat("s", 200)+".sock")
	var stderr bytes.Buffer
	status := cli.Run(t.Context(), newRoot(io.Discard, &stderr, func() {}), []string{"serve", "--socket", socketPath})
	if status != 1 {
		t.Fatalf("serve exit = %d, want 1", status)
	}
	if !strings.Contains(stderr.String(), "serve local API") || !strings.Contains(stderr.String(), "listen on Unix socket") {
		t.Fatalf("stderr = %q, want the cause of the failed bind", stderr.String())
	}
}

// stderrProbe observes each command write before the command can continue.
type stderrProbe func([]byte)

func (observe stderrProbe) Write(p []byte) (int, error) {
	observe(p)
	return len(p), nil
}

func TestServeAnnounces(t *testing.T) {
	skipUnixSocket(t)
	socketDir := testtemp.SocketDirectory(t)
	for _, mode := range []string{"socket", "tcp"} {
		t.Run(mode, func(t *testing.T) {
			home := isolateEndpointEnvironment(t)
			socket := filepath.Join(socketDir, "s")
			args := []string{"serve", "--socket", socket}
			var address string
			if mode == "tcp" {
				port, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				address = port.Addr().String()
				if err := port.Close(); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--listen", address)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var output bytes.Buffer
			want := "varve: listening on " + socket + "\n"
			if mode == "tcp" {
				want += "varve: listening on http://" + address + "; token in " + filepath.Join(home, "serve-token") + "\n"
			}

			stderr := stderrProbe(func(p []byte) {
				if output.Len() == 0 {
					info, err := os.Lstat(socket)
					if err != nil || info.Mode()&os.ModeSocket == 0 {
						t.Errorf("socket missing at first stderr write: %v", err)
					}
					if mode == "tcp" {
						conn, err := net.DialTimeout("tcp", address, time.Second)
						if err != nil {
							t.Errorf("TCP unbound at first stderr write: %v", err)
						} else {
							conn.Close()
						}
					}
				}
				output.Write(p)
				if output.String() == want || !strings.HasPrefix(want, output.String()) {
					cancel()
				}
			})
			status := cli.Run(ctx, newRoot(io.Discard, stderr, cancel), args)
			if status != 0 || output.String() != want {
				t.Fatalf("exit %d, stderr must contain exactly the requested listener announcements", status)
			}
		})
	}
}
