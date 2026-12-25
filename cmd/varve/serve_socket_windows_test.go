// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/rand"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/cli"
)

// skipUnixSocket skips a test of serve's Unix socket: on Windows serve
// listens on a named pipe, which TestServeOnNamedPipe covers.
func skipUnixSocket(t *testing.T) {
	t.Helper()
	t.Skip("serve listens on a named pipe on Windows")
}

// localEndpoint is a named pipe of the test's own.
func localEndpoint(*testing.T) string {
	return "npipe:///varve-test-" + rand.Text()
}

// TestServeOnNamedPipe checks that serve announces the pipe it listens on,
// that a command naming it as its endpoint is answered there, and that a
// second server can take neither that pipe nor a filesystem path.
func TestServeOnNamedPipe(t *testing.T) {
	home := isolateEndpointEnvironment(t)
	endpoint := "npipe:///varve-test-" + rand.Text()

	ctx, cancel := untilTestDeadline(t)
	defer cancel()
	var output lockedBuffer
	announced := make(chan struct{})
	stderr := stderrProbe(func(p []byte) {
		_, _ = output.Write(p)
		if strings.HasSuffix(output.String(), "serve-token\n") {
			close(announced)
		}
	})
	served := make(chan int, 1)
	go func() {
		served <- cli.Run(ctx, newRoot(io.Discard, stderr, cancel), []string{"serve", "--socket", endpoint, "--listen", "127.0.0.1:0"})
	}()
	select {
	case <-announced:
	case <-ctx.Done():
		t.Fatalf("serve did not announce its listeners before the test's deadline, stderr %q", output.String())
	case status := <-served:
		t.Fatalf("serve exit %d, stderr %q", status, output.String())
	}
	want := regexp.MustCompile(`^varve: listening on ` + regexp.QuoteMeta(endpoint) + `\n` +
		`varve: listening on http://127\.0\.0\.1:\d+; token in ` + regexp.QuoteMeta(filepath.Join(home, "serve-token")) + `\n$`)
	if !want.MatchString(output.String()) {
		t.Fatalf("stderr %q; want the pipe and the TCP address announced", output.String())
	}

	var clientErr bytes.Buffer
	if status := cli.Run(ctx, newRoot(io.Discard, &clientErr, func() {}), []string{"storage", "list", "--endpoint", endpoint}); status != 0 {
		t.Fatalf("storage list over the pipe: exit %d, stderr %q", status, clientErr.String())
	}

	t.Setenv("VARVE_HOME", t.TempDir())
	for _, socket := range []string{endpoint, filepath.Join(t.TempDir(), "varve.sock")} {
		var refused bytes.Buffer
		status := cli.Run(ctx, newRoot(io.Discard, &refused, func() {}), []string{"serve", "--socket", socket})
		if status != 1 || !strings.Contains(refused.String(), "serve local API") {
			t.Errorf("second serve on %s: exit %d, stderr %q; want the listener refused", socket, status, refused.String())
		}
	}

	cancel()
	if status := <-served; status != 0 {
		t.Fatalf("serve exit %d after interrupt, stderr %q", status, output.String())
	}
}
