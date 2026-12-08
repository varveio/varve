// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/ui"
)

func TestServerFlagsReachRunners(t *testing.T) {
	hosts := []string{"first.example", "second.example:8080"}
	for _, name := range []string{"serve", "ui"} {
		t.Run(name, func(t *testing.T) {
			var got []string
			var readOnly bool
			root := New(nil, nil, io.Discard, io.Discard, BuildInfo{}, Runners{
				Serve: func(_ context.Context, options ServeOptions) error {
					got, readOnly = options.Authorities, options.ReadOnly
					return nil
				},
				UI: func(_ context.Context, _ io.Writer, options ui.Options, _ bool) error {
					got, readOnly = options.AllowedHosts, options.ReadOnly
					if !options.NoAuth {
						t.Error("UI authentication is still enabled")
					}
					return nil
				},
			})
			args := []string{name, "--allowed-host", hosts[0], "--allowed-host", hosts[1], "--read-only"}
			if name == "ui" {
				args = append(args, "--insecure-no-auth")
			}
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, hosts) {
				t.Errorf("allowed hosts = %v, want %v", got, hosts)
			}
			if !readOnly {
				t.Error("--read-only did not reach the runner")
			}
		})
	}
}

// TestReadOnlyUIServesTheLocalRecord refuses --read-only with a server
// endpoint, whose record the browser would edit through it, before any
// server is reached.
func TestReadOnlyUIServesTheLocalRecord(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	stdout, stderr, exit := runCommand(t, []string{"ui", "--read-only", "--no-open", "--endpoint", "http://127.0.0.1:9", "--listen", "127.0.0.1:0"})
	if exit != exitUsage || stdout != "" || !strings.Contains(stderr, "--read-only serves the local record") {
		t.Fatalf("exit %d, stdout %q, stderr %q", exit, stdout, stderr)
	}
}

// TestReadOnlyFlagIsInTheHelp lists --read-only in the help of ui and serve.
func TestReadOnlyFlagIsInTheHelp(t *testing.T) {
	for _, name := range []string{"ui", "serve"} {
		stdout, stderr, exit := runCommand(t, []string{name, "--read-only", "--help"})
		if exit != 0 || !strings.Contains(stdout, "--read-only") {
			t.Errorf("%s --read-only --help: exit %d, stdout %q, stderr %q", name, exit, stdout, stderr)
		}
	}
}
