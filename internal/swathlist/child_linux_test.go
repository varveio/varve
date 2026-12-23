// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"golang.org/x/sys/unix"
)

// TestAChildOutlivesTheThreadThatStartedIt starts a listing child on an
// OS thread that Go ends once the child is ready. The child is not asked to stop when that
// thread is gone: it runs on until released and ends with a completed
// listing.
func TestAChildOutlivesTheThreadThatStartedIt(t *testing.T) {
	dir := t.TempDir()
	owner, err := CreateLock(filepath.Join(dir, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	folder, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	t.Setenv(childRoleVariable, "wait-for-release")

	child, thread := startOnEndingThread(t, func() (*InventoryChild, error) {
		child, err := startChild(Listing{Source: dir, Output: dir, Report: "report"}, thisChild(t), os.Stderr, owner, folder, 0)
		if err != nil {
			return nil, err
		}
		if !waitForFileWithin(filepath.Join(dir, "child-ready"), waitLimit) {
			return nil, errors.Join(errors.New("the child was not ready"), child.Kill())
		}
		return child, nil
	})
	t.Cleanup(func() { _ = child.Kill() })
	requireThreadGone(t, thread)

	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	end, err := waitChild(t, child)
	if err != nil || end.Result.Status != swath.ListCompleted {
		t.Fatalf("End() = (%+v, %v), want a completed listing", end, err)
	}
}

// startOnEndingThread runs start on an OS thread that Go ends once start
// has returned, and returns its child and that thread's ID. Go never ends
// the main thread, so a goroutine that lands on it holds it until the test
// ends and the start is tried again, elsewhere.
func startOnEndingThread(t *testing.T, start func() (*InventoryChild, error)) (*InventoryChild, int) {
	t.Helper()

	type started struct {
		child  *InventoryChild
		thread int
		err    error
	}
	held := make(chan struct{})
	t.Cleanup(func() { close(held) })
	for range 2 {
		starts := make(chan started, 1)
		go func() {
			// Never unlocked: Go ends this thread when the goroutine returns.
			runtime.LockOSThread()
			if unix.Gettid() == os.Getpid() {
				starts <- started{}
				<-held
				runtime.UnlockOSThread()
				return
			}
			child, err := start()
			starts <- started{child, unix.Gettid(), err}
		}()

		result := <-starts
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.child != nil {
			return result.child, result.thread
		}
	}
	t.Fatal("the start ran on the main thread twice")
	return nil, 0
}

// requireThreadGone waits, within waitLimit, until thread of this process
// has exited and been reaped.
func requireThreadGone(t *testing.T, thread int) {
	t.Helper()

	path := filepath.Join("/proc/self/task", strconv.Itoa(thread))
	deadline := time.Now().Add(waitLimit)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("thread %d did not exit within %s", thread, waitLimit)
}
