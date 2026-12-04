// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package cli

import (
	"os"
	"testing"
)

// testTerminal is a pseudo-terminal, which these tests open on Linux only.
type testTerminal struct {
	tty *os.File
}

func openTerminal(t *testing.T) testTerminal {
	t.Skip("these tests open a pseudo-terminal on Linux only")
	return testTerminal{}
}

func (testTerminal) written(*testing.T) string {
	return ""
}
