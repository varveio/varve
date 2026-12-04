// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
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

// TestServerCommandsTakeTheGlobalVerbose checks that serve and ui read the
// global boolean --verbose rather than a flag of their own.
func TestServerCommandsTakeTheGlobalVerbose(t *testing.T) {
	var serveLogs, uiVerbose bool
	root := New(nil, nil, io.Discard, io.Discard, BuildInfo{}, Runners{
		Serve: func(_ context.Context, options ServeOptions) error {
			serveLogs = options.Logger != nil
			return nil
		},
		UI: func(_ context.Context, _ io.Writer, _ ui.Options, verbose bool) error {
			uiVerbose = verbose
			return nil
		},
	})

	if exit := Run(t.Context(), root, []string{"serve", "--verbose=true"}); exit != exitDone || !serveLogs {
		t.Errorf("serve --verbose=true: exit %d, logger set %v; want %d and true", exit, serveLogs, exitDone)
	}
	if exit := Run(t.Context(), root, []string{"ui", "--verbose=true", "--no-open", "--insecure-no-auth", "--listen", "127.0.0.1:0"}); exit != exitDone || !uiVerbose {
		t.Errorf("ui --verbose=true: exit %d, verbose %v; want %d and true", exit, uiVerbose, exitDone)
	}
}
