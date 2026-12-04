// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

var errNoSpace = errors.New("no space left on device")

type fullWriter struct{}

func (fullWriter) Write([]byte) (int, error) {
	return 0, errNoSpace
}

func TestHelpFlagFailsWhenTheWriteFails(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")
	var stderr bytes.Buffer
	root := New(nil, nil, fullWriter{}, &stderr, BuildInfo{}, Runners{})

	if status := Run(t.Context(), root, []string{"--help"}); status != exitFailure {
		t.Errorf("exit = %d, want %d", status, exitFailure)
	}
	if !strings.Contains(stderr.String(), errNoSpace.Error()) {
		t.Errorf("stderr = %q, want it to name %q", stderr.String(), errNoSpace)
	}
}
