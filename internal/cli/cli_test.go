// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/ui"
)

// TestServerExitAfterAnInterrupt runs serve and ui through Run with a
// runner that, as an interrupt does, cancels the run's context and then
// shuts down: a shutdown that failed exits 1 with its message, and a
// clean one exits 0 (cli.yaml, *Exit codes*).
func TestServerExitAfterAnInterrupt(t *testing.T) {
	failed := errors.New("settle inventory listings")
	for _, args := range [][]string{{"serve"}, {"ui", "--no-open"}} {
		for _, test := range []struct {
			shutdown error
			want     int
		}{
			{failed, exitFailure},
			{nil, exitDone},
		} {
			t.Setenv("VARVE_ENDPOINT", "")
			ctx, interrupt := context.WithCancel(t.Context())
			runners := Runners{
				Serve: func(context.Context, ServeOptions) error {
					interrupt()
					return test.shutdown
				},
				UI: func(context.Context, io.Writer, ui.Options, bool) error {
					interrupt()
					return test.shutdown
				},
			}
			var stderr bytes.Buffer
			root := New(nil, nil, io.Discard, &stderr, BuildInfo{}, runners)

			exit := Run(ctx, root, args)
			if exit != test.want {
				t.Errorf("%v with shutdown %v exited %d, want %d; stderr %q", args, test.shutdown, exit, test.want, stderr.String())
			}
			if reported := strings.Contains(stderr.String(), failed.Error()); reported != (test.shutdown != nil) {
				t.Errorf("%v with shutdown %v wrote %q", args, test.shutdown, stderr.String())
			}
		}
	}
}
