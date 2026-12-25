// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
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

// TestNoSignalReachesTheGroupOfAReapedChild holds a stop's signal to the
// group of a listing child that ignores it at the point of delivery,
// ends the child there, and lets the child's waiter see it exit, the
// waiter then wanting the lock that the signal in flight holds: the waiter
// can neither signal the group nor reap the child until the signal is
// delivered, so it reaches the child's own group, never one that took its
// ID once the child was reaped. No group is signaled once its child is
// found reaped.
type testProcessGroup struct {
	killFn      func(group int, signal syscall.Signal) error
	awaitExitFn func(pid int) error
}

func (group testProcessGroup) kill(pgid int, signal syscall.Signal) error {
	if group.killFn != nil {
		return group.killFn(pgid, signal)
	}
	return (linuxProcessGroup{}).kill(pgid, signal)
}

func (group testProcessGroup) awaitExit(pid int) error {
	if group.awaitExitFn != nil {
		return group.awaitExitFn(pid)
	}
	return (linuxProcessGroup{}).awaitExit(pid)
}

func TestNoSignalReachesTheGroupOfAReapedChild(t *testing.T) {
	exited := make(chan struct{})
	var (
		child      *InventoryChild
		inFlight   atomic.Bool
		violations = make(chan string, 8)
	)
	reaped := func(group int) bool {
		var info unix.Siginfo
		return unix.Waitid(unix.P_PID, group, &info, unix.WEXITED|unix.WNOWAIT|unix.WNOHANG, nil) != nil
	}
	group := testProcessGroup{
		awaitExitFn: func(pid int) error {
			err := (linuxProcessGroup{}).awaitExit(pid)
			// The waiter takes the signals' lock next (observeExit).
			close(exited)
			return err
		},
		killFn: func(group int, signal syscall.Signal) error {
			if signal != syscall.SIGTERM {
				if inFlight.Load() {
					violations <- fmt.Sprintf("the waiter sent %v to the group while a stop's signal was in flight", signal)
				}
				if reaped(group) {
					violations <- fmt.Sprintf("the waiter sent %v to the group of a reaped child", signal)
					return nil
				}
				return (linuxProcessGroup{}).kill(group, signal)
			}

			inFlight.Store(true)
			defer inFlight.Store(false)
			if err := child.command.Process.Kill(); err != nil {
				violations <- fmt.Sprintf("kill the child: %v", err)
			}
			<-exited
			if child.signals.TryLock() {
				child.signals.Unlock()
				violations <- "a stop's signal to the group was in flight without the lock the waiter takes before it reaps the child"
			}
			if reaped(group) {
				violations <- "the child was reaped while a stop's signal to its group was in flight"
				return nil
			}
			return (linuxProcessGroup{}).kill(group, signal)
		},
	}

	dir := t.TempDir()
	owner, err := CreateLock(filepath.Join(dir, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	child = startChildInGroupWith(t, "deaf", dir, owner, true, group)
	requireFile(t, filepath.Join(dir, "child-ready"))

	if err := child.Stop(); err != nil {
		t.Fatal(err)
	}
	waitChild(t, child)
	close(violations)
	for violation := range violations {
		t.Error(violation)
	}
}

// TestAChildWhoseExitCannotBeObservedIsSignaledAlone starts listing
// children in process groups of their own whose exit this process cannot
// observe before reaping them (awaitExit fails), and once their waiters
// have given up on their groups (ungrouped), stops one that stops when
// asked and kills one that does not. No signal is sent to their groups,
// whose IDs nothing then keeps theirs, yet each ends, and the failure is
// ObservationErr's.
func TestAChildWhoseExitCannotBeObservedIsSignaledAlone(t *testing.T) {
	var groupSignals atomic.Int32
	group := testProcessGroup{
		awaitExitFn: func(int) error { return unix.ENOSYS },
		killFn: func(group int, signal syscall.Signal) error {
			groupSignals.Add(1)
			return (linuxProcessGroup{}).kill(group, signal)
		},
	}

	for _, test := range []struct {
		role  string
		end   func(*InventoryChild) error
		check func(ListingEnd, error) bool
	}{
		{role: "wait-for-stop", end: (*InventoryChild).Stop, check: func(end ListingEnd, err error) bool {
			return err == nil && end.Result.Status == swath.ListCanceled
		}},
		{role: "deaf", end: (*InventoryChild).Kill, check: func(_ ListingEnd, err error) bool {
			return errors.Is(err, ErrListingLost) && strings.Contains(err.Error(), "signal: killed")
		}},
	} {
		t.Run(test.role, func(t *testing.T) {
			dir := t.TempDir()
			owner, err := CreateLock(filepath.Join(dir, "owner"))
			if err != nil {
				t.Fatal(err)
			}
			child := startChildInGroupWith(t, test.role, dir, owner, true, group)
			requireUngrouped(t, child)
			// The child acts on SIGTERM, or ignores it, once it is ready.
			requireFile(t, filepath.Join(dir, "child-ready"))

			if err := test.end(child); err != nil {
				t.Fatal(err)
			}
			if end, err := waitChild(t, child); !test.check(end, err) {
				t.Fatalf("End() = (%+v, %v), want the child ended as it was asked", end, err)
			}
			if err := child.ObservationErr(); !errors.Is(err, unix.ENOSYS) {
				t.Fatalf("ObservationErr() = %v, want the failure to observe the child's exit", err)
			}
			if n := groupSignals.Load(); n != 0 {
				t.Fatalf("%d signals sent to the group of a child whose exit was not observed", n)
			}
		})
	}
}

// requireUngrouped waits, within waitLimit, until child's waiter has
// given up on its group (observeExit).
func requireUngrouped(t *testing.T, child *InventoryChild) {
	t.Helper()

	deadline := time.Now().Add(waitLimit)
	for time.Now().Before(deadline) {
		child.signals.Lock()
		ungrouped := child.ungrouped
		child.signals.Unlock()
		if ungrouped {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("the child's waiter did not give up on its group within %s", waitLimit)
}

// TestAChildsEndOutlivesAFailedExitObservation runs listing children in
// process groups of their own whose exit this process cannot observe
// before reaping them (awaitExit fails), one ending its listing denied its
// source, one completing it on a known volume. Each child's end is as it
// said, with no error: the failure is ObservationErr's alone.
func TestAChildsEndOutlivesAFailedExitObservation(t *testing.T) {
	group := testProcessGroup{
		awaitExitFn: func(int) error { return unix.ENOSYS },
	}

	for _, test := range []struct {
		role  string
		check func(ListingEnd) bool
	}{
		{role: "source-denied-end", check: func(end ListingEnd) bool {
			return end.Result.Status == swath.ListFailed && errors.Is(end.Err, swath.ErrSourceDenied)
		}},
		{role: "completed-end-with-volume", check: func(end ListingEnd) bool {
			return end.Result.Status == swath.ListCompleted && end.Err == nil && end.VolumeID != nil && *end.VolumeID == testVolumeID
		}},
	} {
		t.Run(test.role, func(t *testing.T) {
			dir := t.TempDir()
			owner, err := CreateLock(filepath.Join(dir, "owner"))
			if err != nil {
				t.Fatal(err)
			}
			child := startChildInGroupWith(t, test.role, dir, owner, true, group)

			end, err := waitChild(t, child)
			if err != nil || !test.check(end) {
				t.Fatalf("End() = (%+v, %v), want the end the child said", end, err)
			}
			if err := child.ObservationErr(); !errors.Is(err, unix.ENOSYS) {
				t.Fatalf("ObservationErr() = %v, want the failure to observe the child's exit", err)
			}
		})
	}
}
