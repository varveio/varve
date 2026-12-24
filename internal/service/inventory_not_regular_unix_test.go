// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestReadOfAnInventoryWhoseFileIsNotRegular reads the inventory in use
// when its manifest or its files of entries are symbolic links, named
// pipes or sockets (testReadOfAnInventoryWhoseFileIsReplaced).
func TestReadOfAnInventoryWhoseFileIsNotRegular(t *testing.T) {
	// A socket's address is relative to the working directory, so that it
	// stays within a socket path's length.
	socket := func(t *testing.T, path string) error {
		t.Chdir(filepath.Dir(path))
		listener, err := net.Listen("unix", filepath.Base(path))
		if err == nil {
			t.Cleanup(func() { _ = listener.Close() })
		}
		return err
	}
	testReadOfAnInventoryWhoseFileIsReplaced(t, []fileReplacement{
		{"link", func(_ *testing.T, path string) error { return os.Symlink(filepath.Base(path)+".real", path) }},
		{"named pipe", func(_ *testing.T, path string) error { return syscall.Mkfifo(path, 0o600) }},
		{"socket", socket},
	})
}
