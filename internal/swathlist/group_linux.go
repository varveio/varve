// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

// linuxProcessGroup signals and observes a child's Linux process group
// directly via syscall.Kill and waitid(WNOWAIT).
type linuxProcessGroup struct{}

// kill sends signal to the process group whose ID is group.
func (linuxProcessGroup) kill(group int, signal syscall.Signal) error {
	return syscall.Kill(-group, signal)
}

// awaitExit returns once the child whose ID is pid has exited, leaving it
// to be reaped: waitid with WNOWAIT, as os.Process waits on Linux before
// it reaps. Only a nil error says the child has exited and is not yet
// reaped.
func (linuxProcessGroup) awaitExit(pid int) error {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// ownProcessGroup starts command in a process group of its own
// (Command.OwnProcessGroup), and returns the Linux process-group seam.
func ownProcessGroup(command *exec.Cmd) processGroup {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.Setpgid = true
	return linuxProcessGroup{}
}

// signalGroup sends signal to the child's process group, whose ID is the
// child's, unless the child has exited (observeExit). A group whose
// members have all exited is not an error. Once the child's exit could not
// be observed (ungrouped), the child alone is signaled (observeExit).
func (child *InventoryChild) signalGroup(signal syscall.Signal) error {
	child.signals.Lock()
	defer child.signals.Unlock()
	if child.exited {
		return nil
	}
	if child.ungrouped {
		err := child.command.Process.Signal(signal)
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		return err
	}
	err := child.group.kill(child.command.Process.Pid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// observeExit waits for the child, which leads a process group of its
// own, to exit without reaping it, then kills its group, so that nothing
// it started that is still in the group outlives it, and marks it exited
// under the lock signalGroup takes. Until the child is reaped, which
// follows, its ID, and so its group's, stays its own, so a signal sent
// before the mark reaches the child's group and none is sent after it:
// never one to a group that took the ID once the child was reaped.
//
// The wait fails only when the kernel refuses waitid for this process's
// own unreaped child, which is not expected on Linux. Then nothing proves
// the group's ID is still the child's: the group is neither killed nor
// signaled again (ungrouped, set under the lock as soon as the wait
// returns, so a signal sent while the wait was failing may still have
// reached the group), and Stop and Kill signal the child through
// os.Process, with Go's guarantees alone: where Go cannot wait for the
// child either, command.Wait may return while the child runs, and the
// child may be signaled by an ID it no longer holds. The failure is
// returned (ObservationErr).
func (child *InventoryChild) observeExit() error {
	pid := child.command.Process.Pid
	err := child.group.awaitExit(pid)

	child.signals.Lock()
	defer child.signals.Unlock()
	if err != nil {
		child.ungrouped = true
		return fmt.Errorf("observe the listing child's exit: %w", err)
	}
	_ = child.group.kill(pid, syscall.SIGKILL)
	child.exited = true
	return nil
}
