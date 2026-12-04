// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package testtemp gives tests temporary folders the product accepts as
// they are spelled: folders reached through no symlink, as on macOS, where
// the default temporary folder lies under the symlink /var, and folders
// short enough to hold a Unix socket. Only tests import it.
package testtemp

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// socketPathLimit is the longest Unix socket path macOS binds, one byte
// under its 104-byte sun_path; Linux allows more.
const socketPathLimit = 103

// socketNameRoom is the length a test may join below SocketDirectory, such
// as "service/varve.sock".
const socketNameRoom = 24

// Resolve points os.TempDir at the temporary folder with every symlink
// resolved, and on Windows every short name expanded, so t.TempDir and
// os.MkdirTemp return the spelling the product records. It sets TMPDIR,
// which Unix reads, and TMP and TEMP, which Windows reads in that order. A
// TestMain calls it before m.Run; it exits the test binary when the folder
// cannot be resolved.
func Resolve() {
	resolved, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve the temporary folder: %v\n", err)
		os.Exit(1)
	}

	for _, variable := range []string{"TMPDIR", "TMP", "TEMP"} {
		if err := os.Setenv(variable, resolved); err != nil {
			fmt.Fprintf(os.Stderr, "set %s: %v\n", variable, err)
			os.Exit(1)
		}
	}
}

// SocketDirectory returns a private temporary directory with room for a
// socket name up to socketNameRoom bytes. It skips if the temporary location
// leaves too little room even with a short directory name.
func SocketDirectory(t *testing.T) string {
	t.Helper()
	return socketDirectory(t, socketNameRoom)
}

// SocketPath returns a path for the given relative socket name under a
// private temporary directory. It checks the full path against the socket limit.
func SocketPath(t *testing.T, name string) string {
	t.Helper()
	name = filepath.Clean(name)
	return filepath.Join(socketDirectory(t, len(name)), name)
}

func socketDirectory(t *testing.T, nameLength int) string {
	t.Helper()

	bases := []string{os.TempDir(), os.Getenv("GOTMPDIR"), socketFallbackDirectory()}
	for index, base := range bases {
		if base == "" {
			continue
		}
		resolved, err := filepath.EvalSymlinks(base)
		if err != nil {
			if index == 0 {
				t.Fatal(err)
			}
			continue
		}
		directory, err := os.MkdirTemp(resolved, "v")
		if err != nil {
			if index == 0 {
				t.Fatal(err)
			}
			continue
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(directory); err != nil {
				t.Error(err)
			}
		})
		if len(directory)+1+nameLength <= socketPathLimit {
			return directory
		}
	}
	t.Skip("socket fixture: temporary path too long")
	return ""
}

// Disk holds a native temporary directory and the file address that names it.
type Disk struct {
	// Path is the absolute directory in native filesystem syntax.
	Path string
	// Address is the file URL for the directory.
	Address url.URL
}

// NewDisk creates a resolved temporary directory with its file address.
func NewDisk(t testing.TB) Disk {
	t.Helper()
	path := ResolvedDir(t)
	return Disk{Path: path, Address: DiskAddress(path)}
}

// ResolvedDir returns a test-owned temporary directory with an absolute
// path that reaches it without following any symbolic links.
func ResolvedDir(t testing.TB) string {
	t.Helper()

	absolute, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// DiskAddress returns the file URL for an absolute native fixture path.
func DiskAddress(path string) url.URL {
	addressPath := filepath.ToSlash(path)
	if !strings.HasPrefix(addressPath, "/") {
		addressPath = "/" + addressPath
	}
	return url.URL{Scheme: "file", Path: addressPath}
}
