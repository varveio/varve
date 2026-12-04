// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package service

import (
	"fmt"
	"os"
	"path/filepath"
)

func socketDirectory() string {
	if directory := runtimeSocketDirectory(); directory != "" {
		return directory
	}

	return filepath.Join(os.TempDir(), fmt.Sprintf("varveio-%d", os.Getuid()))
}

// SocketPath returns the documented default owner-scoped Unix socket path.
func SocketPath() string {
	return filepath.Join(socketDirectory(), "varve.sock")
}
