// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"net"

	"github.com/varveio/varve/internal/npipe"
)

// pipeDialer dials the named pipe that endpoint, npipe:///NAME, names and
// trusts it only when it belongs to the current account alone (npipe.Dial).
// It is nil when endpoint is no such URL.
func pipeDialer(endpoint string) func(context.Context) (net.Conn, error) {
	path, ok := npipe.Path(endpoint)
	if !ok {
		return nil
	}

	return func(ctx context.Context) (net.Conn, error) {
		return npipe.Dial(ctx, path)
	}
}
