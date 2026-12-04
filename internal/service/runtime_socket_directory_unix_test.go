// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

// shortDirectory is an owner-only directory short enough to bind a socket
// below, under the test's temporary directory.
func shortDirectory(t *testing.T) string {
	t.Helper()

	directory, err := os.MkdirTemp("", "v")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })

	return directory
}

func TestListenRefusesAnotherAccountsSocketDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root owns the root directory")
	}

	_, _, err := listen("/varve.sock")
	if !errors.Is(err, errNotOwnedSocketDirectory) {
		t.Fatalf("listen in a root-owned directory error = %v, want %v", err, errNotOwnedSocketDirectory)
	}
}

func TestListenRefusesSocketDirectorySwappedAfterCheck(t *testing.T) {
	for _, tc := range []struct {
		name string
		swap func(t *testing.T, directory, elsewhere string)
	}{
		{"symlink", func(t *testing.T, directory, elsewhere string) {
			if err := os.Symlink(elsewhere, directory); err != nil {
				t.Fatal(err)
			}
		}},
		{"directory", func(t *testing.T, directory, elsewhere string) {
			if err := os.Rename(elsewhere, directory); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := shortDirectory(t)
			directory := filepath.Join(base, "d")
			elsewhere := filepath.Join(base, "e")
			if err := os.Mkdir(elsewhere, 0o700); err != nil {
				t.Fatal(err)
			}
			socketPath := filepath.Join(directory, "varve.sock")

			checked, err := openSocketDirectory(directory)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(checked)
			if err := os.Rename(directory, filepath.Join(base, "checked")); err != nil {
				t.Fatal(err)
			}
			tc.swap(t, directory, elsewhere)

			listener, _, err := listenIn(checked, socketPath)
			if listener != nil {
				listener.Close()
			}
			if !errors.Is(err, errSocketDirectoryChanged) {
				t.Fatalf("listen after the directory was swapped error = %v, want %v", err, errSocketDirectoryChanged)
			}
			if runtime.GOOS != "linux" {
				return // Only Linux binds through the checked directory's descriptor.
			}
			for _, place := range []string{directory, filepath.Join(base, "checked")} {
				entries, err := os.ReadDir(place)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != 0 {
					t.Errorf("%s holds %v after the refused bind, want nothing", place, entries)
				}
			}
		})
	}
}

func TestListenLeavesStaleSocketInSwappedDirectory(t *testing.T) {
	base := shortDirectory(t)
	directory := filepath.Join(base, "d")
	elsewhere := filepath.Join(base, "e")
	if err := os.Mkdir(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(directory, "varve.sock")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(elsewhere, "varve.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}

	checked, err := openSocketDirectory(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(checked)
	if err := os.Rename(directory, filepath.Join(base, "checked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(elsewhere, directory); err != nil {
		t.Fatal(err)
	}

	listener, _, err := listenIn(checked, socketPath)
	if listener != nil {
		listener.Close()
	}
	if err == nil {
		t.Fatal("listen after the directory was swapped succeeded")
	}
	if _, err := os.Lstat(socketPath); err != nil {
		t.Fatalf("stale socket in the unchecked directory was removed: %v", err)
	}
}

func TestListenKeepsLiveSocketInSwappedOutDirectory(t *testing.T) {
	base := shortDirectory(t)
	directory := filepath.Join(base, "d")
	elsewhere := filepath.Join(base, "e")
	if err := os.Mkdir(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(directory, "varve.sock")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(elsewhere, "varve.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}

	checked, err := openSocketDirectory(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(checked)
	live, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	moved := filepath.Join(base, "checked")
	if err := os.Rename(directory, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(elsewhere, directory); err != nil {
		t.Fatal(err)
	}

	listener, _, err := listenIn(checked, socketPath)
	if listener != nil {
		listener.Close()
	}
	if err == nil {
		t.Fatal("listen after the directory was swapped succeeded")
	}
	if _, err := os.Lstat(filepath.Join(moved, "varve.sock")); err != nil {
		t.Fatalf("live socket in the checked directory was removed: %v", err)
	}
}

func TestRemoveStaleSocketKeepsSocketProbedByPath(t *testing.T) {
	directory := shortDirectory(t)
	socketPath := filepath.Join(directory, "varve.sock")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	checked, err := openSocketDirectory(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(checked)

	err = removeStaleSocket(checked, "varve.sock", socketPath, false)
	want := "stale Unix socket left in place: " + socketPath +
		" accepts no connections; if no varve service uses it, remove it: rm -- '" + socketPath + "'"
	if !errors.Is(err, errStaleSocketLeft) || err.Error() != want {
		t.Fatalf("remove stale socket probed by path error = %v, want %v with message %q", err, errStaleSocketLeft, want)
	}
	if _, err := os.Lstat(socketPath); err != nil {
		t.Fatalf("stale socket probed by path was removed: %v", err)
	}
}

func TestShellQuotedKeepsSingleQuoteLiteral(t *testing.T) {
	got := shellQuoted("/run/it's/varve.sock")
	want := `'/run/it'\''s/varve.sock'`
	if got != want {
		t.Fatalf("shellQuoted = %s, want %s", got, want)
	}
}
