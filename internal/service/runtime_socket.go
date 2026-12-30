// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"time"
)

const shutdownTimeout = 5 * time.Second

// SocketFolderError is a socket folder that is not this account's alone,
// where OpenSocket binds nothing.
type SocketFolderError struct {
	// Folder is the folder of the socket path.
	Folder string
	// Link is Folder, or the folder that holds it, when that is a symbolic
	// link, and empty otherwise.
	Link string
	err  error
}

func (e *SocketFolderError) Error() string {
	return fmt.Sprintf("%s: %v", e.Folder, e.err)
}

func (e *SocketFolderError) Unwrap() error {
	return e.err
}

// OpenToOthers reports a folder of this account's that other accounts can
// open, which its owner can close to them. Any other is a symbolic link
// (Link) or not this account's own folder: another account's, or not a
// folder.
func (e *SocketFolderError) OpenToOthers() bool {
	return errors.Is(e.err, errSocketDirectoryOpenToOthers)
}

var errSocketDirectoryOpenToOthers = errors.New("socket directory must be accessible only by its owner")

var errSocketDirectoryLink = errors.New("socket directory and its parent must not be symbolic links")

// SocketPathTooLongError is a socket path this system cannot bind or connect
// to: one longer than a Unix socket address holds or, where the socket is bound
// through its folder's descriptor, one whose name is too long for that
// folder (NameLimit).
type SocketPathTooLongError struct {
	Path string
	// Limit is the longest path, in bytes, this system binds and connects to.
	Limit int
	// NameLimit, when not zero, is the longest name, in bytes, of a socket
	// bound in the folder of Path: on Linux the socket is bound through the
	// folder's descriptor (heldSocketAddress), so the length of Path does
	// not count and the length of its name does.
	NameLimit int
}

func (e *SocketPathTooLongError) Error() string {
	if e.NameLimit > 0 {
		return fmt.Sprintf("socket name is %d bytes, more than the %d a socket in its folder can have", len(filepath.Base(e.Path)), e.NameLimit)
	}
	return fmt.Sprintf("socket path is %d bytes, more than the %d a Unix socket address holds", len(e.Path), e.Limit)
}

func serveSocket(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := newServer(handler)
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(listener)
	}()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve Unix socket: %w", err)
	case <-ctx.Done():
		shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := server.Shutdown(shutdownContext); err != nil {
			_ = server.Close()
			return fmt.Errorf("shut down Unix service: %w", err)
		}
		if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve Unix socket: %w", err)
		}

		return nil
	}
}
