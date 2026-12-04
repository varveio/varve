// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/testtemp"
)

// TestServeAnnouncesHostilePathsEscaped checks that a newline in the
// socket path and a directional control in the varve home, so in the token
// path, reach the start-up lines escaped, so neither forges a line.
func TestServeAnnouncesHostilePathsEscaped(t *testing.T) {
	skipUnixSocket(t)
	isolateEndpointEnvironment(t)
	home := filepath.Join(t.TempDir(), "home‮")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VARVE_HOME", home)
	socketDir := testtemp.SocketDirectory(t)
	socket := filepath.Join(socketDir, "s\nvarve: forged")

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var output strings.Builder
	stderr := stderrProbe(func(p []byte) {
		output.Write(p)
		if strings.HasSuffix(output.String(), "serve-token\n") {
			cancel()
		}
	})
	status := cli.Run(ctx, newRoot(io.Discard, stderr, cancel), []string{"serve", "--socket", socket, "--listen", "127.0.0.1:0"})

	want := regexp.MustCompile(`^varve: listening on ` + regexp.QuoteMeta(socketDir+`/s\u{A}varve: forged`) + `\n` +
		`varve: listening on http://127\.0\.0\.1:\d+; token in ` + regexp.QuoteMeta(filepath.Dir(home)+`/home\u{202E}/serve-token`) + `\n$`)
	if status != 0 || !want.MatchString(output.String()) {
		t.Fatalf("exit %d, stderr %q; want the paths escaped on two lines", status, output.String())
	}
}
