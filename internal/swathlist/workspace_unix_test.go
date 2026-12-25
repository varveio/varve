// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathlist

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestAFolderReplacedWithAPipeAtItsOpenIsNotWaitedOn puts a named pipe
// that nothing writes to in a workspace's folder's place between its look
// and its open: the open does not wait on it, and the folder is not said
// to be absent.
func TestAFolderReplacedWithAPipeAtItsOpenIsNotWaitedOn(t *testing.T) {
	home, ops := movedAsideAtOpen(t, func(folder string) {
		if err := syscall.Mkfifo(folder, 0o600); err != nil {
			t.Error(err)
		}
	})
	done := make(chan error, 1)
	go func() { done <- inspectFolder(home, ops) }()
	select {
	case err := <-done:
		requireNotRealFolder(t, err)
	case <-time.After(waitLimit):
		t.Errorf("the open did not return within %s", waitLimit)
		// Holding both ends of the pipe lets the open that waits on it go.
		pipe, err := os.OpenFile(filepath.Join(home, "inventories", "fs_one"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		<-done
		_ = pipe.Close()
	}
}
