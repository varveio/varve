// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"net/http"
	"sync"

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

// CheckSocketPath refuses nothing: OpenSocket checks a pipe's name.
func CheckSocketPath(string) error { return nil }

// OpenSocket creates the owner-only named pipe that path, an npipe:///NAME
// endpoint, names, before the record it will serve is opened: serve then
// answers on it with a handler until ctx ends. The caller must close it on
// return; a second close does nothing.
func OpenSocket(path string) (serve func(context.Context, http.Handler) error, close func(), err error) {
	listener, err := npipe.Listen(path)
	if err != nil {
		return nil, nil, err
	}

	return func(ctx context.Context, handler http.Handler) error {
		return serveSocket(ctx, listener, handler)
	}, sync.OnceFunc(func() { _ = listener.Close() }), nil
}
