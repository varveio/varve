// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/testtemp"
)

func TestServeCreatesPrivateSocketAndShutsDownCleanly(t *testing.T) {
	socketPath := filepath.Join(testtemp.SocketDirectory(t), "service", "varve.sock")
	selected, err := OpenServer(context.Background(), Home(t.TempDir()), "1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer selected.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, socketPath, selected.Handler()) }()
	waitForSocket(t, socketPath)
	directoryInfo, err := os.Stat(filepath.Dir(socketPath))
	if err != nil || directoryInfo.Mode().Perm() != 0o700 {
		t.Fatalf("directory = (%v, %v)", directoryInfo, err)
	}
	socketInfo, err := os.Lstat(socketPath)
	if err != nil || socketInfo.Mode().Perm() != 0o600 {
		t.Fatalf("socket = (%v, %v)", socketInfo, err)
	}
	if stat, ok := socketInfo.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != os.Geteuid() {
		t.Fatalf("created socket is not owned by the current user: %v", socketInfo.Sys())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(socketPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket remains after shutdown: %v", err)
	}
}

func TestListenExistingDirectory(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mode      os.FileMode
		wantError bool
	}{
		{"owner-only", 0o700, false},
		{"group-readable-searchable", 0o750, true},
		{"world-readable-searchable", 0o755, true},
		{"searchable", 0o711, true},
		{"group-writable", 0o775, true},
		{"other-writable", 0o757, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := testtemp.SocketDirectory(t)
			if err := os.Chmod(directory, tc.mode); err != nil {
				t.Fatal(err)
			}

			listener, entry, err := listen(filepath.Join(directory, "service.sock"))
			if listener != nil {
				defer closeSocket(listener, entry)
			}
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), "socket directory must be accessible only by its owner") {
					t.Errorf("listen error = %v, want owner-only directory error", err)
				}
			} else if err != nil {
				t.Errorf("listen error = %v", err)
			}

			info, err := os.Stat(directory)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != tc.mode {
				t.Errorf("directory mode = %#o, want %#o", got, tc.mode)
			}
		})
	}
}

func TestListenRejectsUnsafePathsAndPreservesReplacementSocket(t *testing.T) {
	directory := testtemp.SocketDirectory(t)
	regular := filepath.Join(directory, "regular")
	if err := os.WriteFile(regular, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := listen(regular); err == nil || !strings.Contains(err.Error(), "must be a Unix socket") {
		t.Fatalf("listen(regular) error = %v", err)
	}
	symlink := filepath.Join(directory, "link")
	if err := os.Symlink(regular, symlink); err != nil {
		t.Fatal(err)
	}
	if _, _, err := listen(symlink); err == nil || !strings.Contains(err.Error(), "must be a Unix socket") {
		t.Fatalf("listen(symlink) error = %v", err)
	}

	socketPath := filepath.Join(directory, "service.sock")
	created, entry, err := listen(socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSocket(created, entry)
	if err := os.Rename(socketPath, socketPath+".original"); err != nil {
		t.Fatal(err)
	}
	replacement, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	if err := removeSameSocket(entry); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(socketPath); err != nil {
		t.Fatalf("replacement socket was removed: %v", err)
	}
}

func TestListenReplacesOwnedStaleSocket(t *testing.T) {
	socketPath := filepath.Join(testtemp.SocketDirectory(t), "stale.sock")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}

	listener, entry, err := listen(socketPath)
	if runtime.GOOS != "linux" {
		// Elsewhere the probe dials the path, which may name another directory.
		if !errors.Is(err, errStaleSocketLeft) {
			t.Fatalf("listen stale socket error = %v, want %v", err, errStaleSocketLeft)
		}
		return
	}
	if err != nil {
		t.Fatalf("listen stale socket: %v", err)
	}
	defer closeSocket(listener, entry)
}

func TestListenRejectsSymlinkedSocketDirectory(t *testing.T) {
	directory := t.TempDir()
	symlink := filepath.Join(directory, "link")
	if err := os.Symlink(t.TempDir(), symlink); err != nil {
		t.Fatal(err)
	}

	if _, _, err := listen(filepath.Join(symlink, "varve.sock")); err == nil {
		t.Fatalf("listen symlink directory error = %v", err)
	}
}

func waitForSocket(t *testing.T, socketPath string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		info, err := os.Lstat(socketPath)
		if err == nil && info.Mode()&os.ModeSocket != 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("socket %q was not created", socketPath)
}

func TestListenNamesTheSocketOfARunningService(t *testing.T) {
	socketPath := filepath.Join(testtemp.SocketDirectory(t), "running.sock")
	listener, entry, err := listen(socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSocket(listener, entry)
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			_ = connection.Close()
		}
	}()

	_, _, err = listen(socketPath)
	want := "varve service is already running on " + socketPath + "; to serve another record, use --socket PATH"
	if !errors.Is(err, errServiceRunning) || err.Error() != want {
		t.Fatalf("second listen error = %v, want %q", err, want)
	}
}

// TestOpenSocketClosesOnce closes a socket twice, with two files opened
// between the calls that take the descriptor numbers the first close
// freed: the second close leaves them open.
func TestOpenSocketClosesOnce(t *testing.T) {
	socketPath := filepath.Join(testtemp.SocketDirectory(t), "varve.sock")
	_, closeSocket, err := OpenSocket(socketPath)
	if err != nil {
		t.Fatal(err)
	}
	closeSocket()

	var files []*os.File
	for range 2 {
		file, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		files = append(files, file)
	}
	closeSocket()
	for _, file := range files {
		if _, err := file.Stat(); err != nil {
			t.Errorf("a file opened after the first close, after the second: %v", err)
		}
	}
}
