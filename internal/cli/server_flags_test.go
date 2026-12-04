// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/ui"
)

func TestServerFlagsReachRunners(t *testing.T) {
	hosts := []string{"first.example", "second.example:8080"}
	for _, name := range []string{"serve", "ui"} {
		t.Run(name, func(t *testing.T) {
			var got []string
			root := New(nil, nil, io.Discard, io.Discard, BuildInfo{}, Runners{
				Serve: func(_ context.Context, options ServeOptions) error {
					got = options.Authorities
					return nil
				},
				UI: func(_ context.Context, _ io.Writer, options ui.Options, _ bool) error {
					got = options.AllowedHosts
					if !options.NoAuth {
						t.Error("UI authentication is still enabled")
					}
					return nil
				},
			})
			args := []string{name, "--allowed-host", hosts[0], "--allowed-host", hosts[1]}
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
		})
	}
}
