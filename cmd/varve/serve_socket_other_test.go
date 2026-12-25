// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package main

import (
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// skipUnixSocket lets a test of serve's Unix socket run: serve listens on
// one outside Windows.
func skipUnixSocket(*testing.T) {}

// localEndpoint is a Unix socket in a folder of its own.
func localEndpoint(t *testing.T) string {
	t.Helper()
	return filepath.Join(testtemp.SocketDirectory(t), "varve.sock")
}
