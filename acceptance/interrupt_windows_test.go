// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	privateConsoleArgument  = "varve-acceptance-private-console"
	interruptHelperArgument = "varve-acceptance-interrupt"
)

var (
	consoleKernel         = windows.NewLazySystemDLL("kernel32.dll")
	attachConsole         = consoleKernel.NewProc("AttachConsole")
	freeConsole           = consoleKernel.NewProc("FreeConsole")
	setConsoleCtrlHandler = consoleKernel.NewProc("SetConsoleCtrlHandler")
)

// runWithPrivateConsole starts the test runner on its own console so it
// can launch background processes in separate groups on that console.
func runWithPrivateConsole() {
	if len(os.Args) > 1 && os.Args[1] == privateConsoleArgument {
		os.Args = append(os.Args[:1], os.Args[2:]...)
		return
	}

	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if err := bindPrivateConsoleLifetime(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	cmd := exec.Command(exe, append([]string{privateConsoleArgument}, os.Args[1:]...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_CONSOLE,
		HideWindow:    true,
	}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// bindPrivateConsoleLifetime puts the launcher in a job before it starts
// the private runner. Windows enrolls the runner and its descendants at
// creation. Only the launcher owns the non-inheritable job handle, so
// Windows kills the rest of the job when the launcher exits.
func bindPrivateConsoleLifetime() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("create private console job: %w", err)
	}

	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return fmt.Errorf("set private console job limits: %w", err)
	}

	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		windows.CloseHandle(job)
		return fmt.Errorf("assign launcher to private console job: %w", err)
	}

	// Keep the handle open until launcher exit. Closing it also kills the
	// launcher while it is still running.
	return nil
}

func prepareBackgroundInterrupt(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

func sendBackgroundInterrupt(ctx context.Context, process *os.Process) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}

	// Keep the handle open while the helper uses the PID so it cannot be
	// reused. The process may have exited while its output is still draining.
	var result error
	err = process.WithHandle(func(handle uintptr) {
		result = checkBackgroundExited(windows.Handle(handle))
		if result != nil {
			return
		}

		cmd := exec.CommandContext(ctx, exe, interruptHelperArgument, strconv.Itoa(process.Pid))
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		if output, err := cmd.CombinedOutput(); err != nil {
			// The process may have exited just before the helper attached.
			result = checkBackgroundExited(windows.Handle(handle))
			if result == nil {
				result = fmt.Errorf("console interrupt helper: %w: %s", err, output)
			}
		}
	})
	if err != nil {
		// Windows gives every started process a handle. In this harness
		// only Wait releases it, even while output is still draining.
		return os.ErrProcessDone
	}
	return result
}

// checkBackgroundExited checks the kernel process state before cmd.Wait
// has finished reading its output.
func checkBackgroundExited(handle windows.Handle) error {
	state, err := windows.WaitForSingleObject(handle, 0)
	if err != nil {
		return err
	}
	if state == windows.WAIT_OBJECT_0 {
		return os.ErrProcessDone
	}
	return nil
}

// killAfterInterruptFailure distinguishes termination from a natural exit
// that occurred after the signal attempt.
func killAfterInterruptFailure(process *os.Process) error {
	var result error
	err := process.WithHandle(func(raw uintptr) {
		handle := windows.Handle(raw)
		result = checkBackgroundExited(handle)
		if result != nil {
			return
		}

		if err := windows.TerminateProcess(handle, 1); err != nil {
			result = err
			if errors.Is(checkBackgroundExited(handle), os.ErrProcessDone) {
				result = os.ErrProcessDone
			}
		}
	})
	if err != nil {
		// This handle belongs to a started process and only Wait releases it.
		return os.ErrProcessDone
	}
	return result
}

// The helper attaches to the test runner's private console and targets
// Varve's process group.
func runBackgroundInterruptHelper() {
	if len(os.Args) != 3 || os.Args[1] != interruptHelperArgument {
		return
	}

	if err := interruptConsole(os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func interruptConsole(arg string) error {
	// Group zero broadcasts to every process on the console.
	pid, err := strconv.ParseUint(arg, 10, 32)
	if err != nil {
		return err
	}
	if pid == 0 {
		return fmt.Errorf("invalid process group: %s", arg)
	}

	// A process in a headless session can still have a console. FreeConsole
	// also succeeds when there is nothing to detach from.
	if ok, _, err := freeConsole.Call(); ok == 0 {
		return fmt.Errorf("FreeConsole: %w", err)
	}
	if ok, _, err := attachConsole.Call(uintptr(pid)); ok == 0 {
		return fmt.Errorf("AttachConsole: %w", err)
	}

	// Keep the sender alive if it receives a console-wide Ctrl-Break.
	handleBreak := syscall.NewCallback(func(event uint32) uintptr {
		if event == windows.CTRL_BREAK_EVENT {
			return 1
		}
		return 0
	})
	if ok, _, err := setConsoleCtrlHandler.Call(handleBreak, 1); ok == 0 {
		return fmt.Errorf("SetConsoleCtrlHandler: %w", err)
	}

	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid))
}

// TestBackgroundVarveEndsBeforeFallbackKill covers a process that has
// exited at the OS level when interrupt falls back to killing it.
func TestBackgroundVarveEndsBeforeFallbackKill(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), exe, relayArgument)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()

	// Wait on the native handle before starting the harness waiter, so
	// the process is already gone even if cmd.Wait hasn't reaped it yet.
	var state uint32
	var waitErr error
	if err := cmd.Process.WithHandle(func(handle uintptr) {
		state, waitErr = windows.WaitForSingleObject(windows.Handle(handle), 5000)
	}); err != nil {
		t.Fatal(err)
	}
	if waitErr != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("waiting for relay exit: state %d, error %v", state, waitErr)
	}

	b := &backgroundVarve{cmd: cmd, done: make(chan struct{})}
	go func() {
		b.err = cmd.Wait()
		close(b.done)
	}()
	ended, err := b.finishFailedInterrupt(syscall.EWINDOWS)
	<-b.done
	if ended != endedBefore || err != nil || b.err != nil {
		t.Fatalf("fallback returned (%v, %v) with wait error %v, want endedBefore with exit 0", ended, err, b.err)
	}
}
