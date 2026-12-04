// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"net/http"

	"github.com/varveio/varve/internal/npipe"
)

// SocketPath returns the documented default endpoint of the local API on
// Windows, the named pipe npipe:///varveio-SID of the current account. It
// is empty when the account cannot be identified, and serving it fails.
func SocketPath() string {
	endpoint, err := npipe.DefaultURL()
	if err != nil {
		return ""
	}

	return endpoint
}

// Serve exposes handler on the owner-only named pipe that socketPath, an
// npipe:///NAME endpoint, names until ctx ends.
func Serve(ctx context.Context, socketPath string, handler http.Handler) error {
	listener, err := npipe.Listen(socketPath)
	if err != nil {
		return err
	}
	defer listener.Close()

	return serveSocket(ctx, listener, handler)
}

// OpenSocket creates the record's owner-only named pipe that path, an
// npipe:///NAME endpoint, names. The caller must close it when the other
// listeners fail to bind or serving ends.
func (selected *Server) OpenSocket(path string) (serve func(context.Context) error, close func(), err error) {
	listener, err := npipe.Listen(path)
	if err != nil {
		return nil, nil, err
	}

	return func(ctx context.Context) error {
		return serveSocket(ctx, listener, selected.Handler())
	}, func() { _ = listener.Close() }, nil
}
