// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/ui"
)

// TestServeFailureEscapesItsText checks that the final serve error reaches
// stderr printable: a line break or a directional control inside one
// error is escaped, while each error errors.Join joined keeps its own line.
func TestServeFailureEscapesItsText(t *testing.T) {
	failure := errors.Join(
		errors.New("serve local API: \"/tmp/s\nvarve: listening on /tmp/forged\""),
		errors.New("serve loopback listener: /tmp/‮kcos.s"),
	)
	var stderr bytes.Buffer
	root := New(nil, nil, &stderr, &stderr, BuildInfo{}, Runners{
		Serve: func(context.Context, ServeOptions) error {
			return failure
		},
	})

	exit := Run(t.Context(), root, []string{"serve"})

	want := "error: serve local API: \"/tmp/s\\u{A}varve: listening on /tmp/forged\"\n" +
		"serve loopback listener: /tmp/\\u{202E}kcos.s\n"
	if exit != exitFailure || stderr.String() != want {
		t.Errorf("exit = %d, stderr %q; want %d and %q", exit, stderr.String(), exitFailure, want)
	}
}

// TestServerFlagsReachRunners runs serve and ui with --allowed-host twice,
// --read-only and the global boolean --verbose, which they read rather
// than a flag of their own, and checks that each reaches the runner.
func TestServerFlagsReachRunners(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	hosts := []string{"first.example", "second.example:8080"}
	for _, name := range []string{"serve", "ui"} {
		t.Run(name, func(t *testing.T) {
			var got []string
			var readOnly, verbose bool
			root := New(nil, nil, io.Discard, io.Discard, BuildInfo{}, Runners{
				Serve: func(_ context.Context, options ServeOptions) error {
					got, readOnly, verbose = options.Authorities, options.ReadOnly, options.Logger != nil
					return nil
				},
				UI: func(_ context.Context, _ io.Writer, options ui.Options, logs bool) error {
					got, readOnly, verbose = options.AllowedHosts, options.ReadOnly, logs
					if !options.NoAuth {
						t.Error("UI authentication is still enabled")
					}
					return nil
				},
			})
			args := []string{name, "--allowed-host", hosts[0], "--allowed-host", hosts[1], "--read-only", "--verbose=true"}
			if name == "ui" {
				args = append(args, "--insecure-no-auth", "--no-open", "--listen", "127.0.0.1:0")
			}
			if exit := Run(t.Context(), root, args); exit != exitDone {
				t.Fatalf("exit %d, want %d", exit, exitDone)
			}
			if !slices.Equal(got, hosts) || !readOnly || !verbose {
				t.Errorf("allowed hosts %v, read-only %t, verbose %t; want %v, true and true", got, readOnly, verbose, hosts)
			}
		})
	}
}
