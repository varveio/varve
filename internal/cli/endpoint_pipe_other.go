// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package cli

import (
	"context"
	"net"
)

// pipeDialer is nil: a named pipe endpoint exists only on Windows.
func pipeDialer(string) func(context.Context) (net.Conn, error) {
	return nil
}
