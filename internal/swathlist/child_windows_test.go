// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	swath "github.com/varveio/swath/command"
	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/testtemp"
)

// testRoleVariable makes this test binary play a carrier (runCarrierRole)
// instead of running the tests.
const testRoleVariable = "SWATHLIST_TEST_ROLE"

// preparationBarrierVariable is the address a child in the role
// hold-before-preparation or hold-unprepared connects to once it runs.
const preparationBarrierVariable = "SWATHLIST_TEST_PREPARATION_BARRIER"

// carrierHoldVariable, set to "created", holds a carrier between creating
// its child and recording it.
const carrierHoldVariable = "SWATHLIST_TEST_CARRIER_HOLD"

// orphanLimit is how long a held child lives when nothing ends it.
const orphanLimit = 2 * waitLimit

func runChildTests(m *testing.M) int {
	if os.Getenv(testRoleVariable) == "carrier" {
		return runCarrierRole(os.Args[1])
	}
	return m.Run()
}

func runChildRole(role string) int {
	switch role {
	case "wait-for-carrier", "ignore-cancellation":
		return observeWindowsCarrier(role)
	case "read-short-listing":
		return readShortListing()
	case "hold-before-listing":
		return runListingAfterRelease()
	case "hold-before-preparation":
		return holdBeforePreparation()
	case "hold-unprepared":
		// Let the carrier's start return without preparing at all.
		reportChildPreparation(nil)
		return holdBeforePreparation()
	default:
		return RunChild(os.Stdin, os.Stdout, os.Stderr)
	}
}

// TestWindowsListingChildKeepsInputFailure sends a prefix the child can
// accept, then fails the same write before the full input is delivered.
func TestWindowsListingChildKeepsInputFailure(t *testing.T) {
	t.Setenv(childRoleVariable, "read-short-listing")
	owner, err := CreateLock(filepath.Join(t.TempDir(), "owner"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()

	command, err := childCommand(thisChild(t), nil, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("injected stdin write failure")
	command.Stdin = partialListingInput{err: writeErr}
	lines, output, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer lines.Close()
	command.Stdout = output

	owned, err := startOwnedChild(command, owner.file)
	_ = output.Close()
	if err != nil {
		t.Fatal(err)
	}
	child := watchChild(command, nil, owned, lines, false, nil)
	defer child.Kill()
	waitWindowsCarrierTest(t, child)
	end, err := child.End()
	if end.Result.Status != swath.ListCompleted || !errors.Is(err, writeErr) {
		t.Fatalf("End() = (%+v, %v), want a completed end record and %v", end, err, writeErr)
	}
}

type partialListingInput struct {
	err error
}

func (partialListingInput) Read([]byte) (int, error) {
	panic("io.Copy must use WriteTo")
}

func (input partialListingInput) WriteTo(pipe io.Writer) (int64, error) {
	document := strings.NewReader("prefix suffix")
	return document.WriteTo(partialListingWriter{pipe: pipe, err: input.err})
}

type partialListingWriter struct {
	pipe io.Writer
	err  error
}

func (writer partialListingWriter) Write(p []byte) (int, error) {
	n, err := writer.pipe.Write(p[:len("prefix")])
	if err != nil {
		return n, err
	}
	return n, writer.err
}

func readShortListing() int {
	_, stop, err := PrepareChild()
	if err != nil {
		return failRole(err)
	}
	defer stop()
	input, err := io.ReadAll(os.Stdin)
	if err != nil || string(input) != "prefix" {
		return failRole(fmt.Errorf("child read %q (%v), want prefix", input, err))
	}
	writer := &lineWriter{output: os.Stdout}
	writer.write(childLine{End: &endLine{Status: swath.ListCompleted}})
	return 0
}

// TestWindowsPreparationReportFailureStopsChild uses a report pipe whose
// reader has closed. The child must stop before it reads the listing.
func TestWindowsPreparationReportFailureStopsChild(t *testing.T) {
	t.Run("before listing", func(t *testing.T) {
		passBrokenPreparationPipe(t)
		input := strings.NewReader("unread listing")
		var lines, log bytes.Buffer
		code := RunChild(input, &lines, &log)
		pipeFailed := strings.Contains(log.String(), windows.ERROR_NO_DATA.Error()) ||
			strings.Contains(log.String(), windows.ERROR_BROKEN_PIPE.Error())
		if code != 1 || input.Len() != len("unread listing") || lines.Len() != 0 || !pipeFailed {
			t.Fatalf("RunChild() = %d, stdin left = %d, stdout = %q, log = %q", code, input.Len(), &lines, &log)
		}
	})

	t.Run("alongside preparation failure", func(t *testing.T) {
		passBrokenPreparationPipe(t)
		t.Setenv(folderDescriptorVariable, "2147483644")
		_, _, err := PrepareChild()
		pipeFailed := errors.Is(err, windows.ERROR_NO_DATA) || errors.Is(err, windows.ERROR_BROKEN_PIPE)
		if !errors.Is(err, windows.ERROR_INVALID_HANDLE) || !pipeFailed {
			t.Fatalf("PrepareChild() = %v, want both the invalid anchor and the broken report pipe", err)
		}
	})
}

func passBrokenPreparationPipe(t *testing.T) {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer write.Close()
	if err := read.Close(); err != nil {
		t.Fatal(err)
	}
	command := &exec.Cmd{}
	handle, err := passHandle(command, write, childPreparationVariable)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(childPreparationVariable, fmt.Sprint(handle))
}

func observeWindowsCarrier(role string) int {
	listing, err := ReadListing(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ctx, stop, err := PrepareChild()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer stop()

	connection, err := net.DialTimeout("tcp", listing.Source, waitLimit)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer connection.Close()

	select {
	case <-ctx.Done():
	case <-time.After(waitLimit):
		fmt.Fprintln(os.Stderr, "carrier never canceled the child")
		return 1
	}
	if role == "ignore-cancellation" {
		time.Sleep(waitLimit)
		return 1
	}

	writer := &lineWriter{output: os.Stdout}
	writer.write(childLine{End: &endLine{Status: swath.ListCanceled, Class: "terminated", ExitCode: 143, Resumable: true}})
	return 143
}

func TestWindowsListingChildFollowsCarrier(t *testing.T) {
	t.Run("stop writes end", func(t *testing.T) {
		child, _ := startWindowsCarrierTest(t, "wait-for-carrier", 5*time.Second)
		if err := child.Stop(); err != nil {
			t.Fatal(err)
		}
		waitWindowsCarrierTest(t, child)
		end, err := child.End()
		if err != nil || end.Result.Status != swath.ListCanceled || end.Err == nil {
			t.Fatalf("End() = (%+v, %v), want a canceled listing", end, err)
		}
	})

	t.Run("closed carrier bounds exit", func(t *testing.T) {
		child, _ := startWindowsCarrierTest(t, "ignore-cancellation", time.Second)
		if err := child.carrier.Close(); err != nil {
			t.Fatal(err)
		}
		waitWindowsCarrierTest(t, child)
		if _, err := child.End(); !errors.Is(err, ErrListingLost) || !strings.Contains(err.Error(), "exit status 143") {
			t.Fatalf("End() error = %v, want listing lost after the carrier allowance (exit status 143)", err)
		}
	})
}

// TestWindowsOwnerLockRefusesAnInaccessibleRecordedProcess records a
// process this one may not open: whether it is the child still running
// cannot be told, so the owner lock is refused and its byte left free.
func TestWindowsOwnerLockRefusesAnInaccessibleRecordedProcess(t *testing.T) {
	inaccessible := startUnopenableProcess(t)
	process, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, inaccessible)
	if err == nil {
		_ = windows.CloseHandle(process)
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("open a process whose DACL denies this user = %v, want access denied", err)
	}

	born, err := processCreationTime(windows.CurrentProcess())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "owner")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	// Combine the inaccessible PID with this test process's creation time.
	var record [childRecordSize]byte
	binary.LittleEndian.PutUint32(record[:4], inaccessible)
	binary.LittleEndian.PutUint64(record[4:], born)
	if _, err := file.WriteAt(record[:], childRecordOffset); err != nil {
		t.Fatal(err)
	}
	err = lockNonblocking(file, true)
	if err == nil {
		_ = unlock(file)
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("acquire with an inaccessible recorded process = %v, want access denied", err)
	}
	if err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_FAIL_IMMEDIATELY|windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{}); err != nil {
		t.Fatalf("lock byte after the refusal = %v, want it free", err)
	}
	if err := unlock(file); err != nil {
		t.Fatal(err)
	}
}

// startUnopenableProcess starts this test binary, running no test, with a
// DACL that denies this user what checkChildOwner opens a process for, and
// returns its ID. Its handle is held until the test ends, so the ID names
// that process even after it exits. An elevated account may open the System
// process, so only a DACL of the test's own makes the refusal repeatable;
// SeDebugPrivilege, which would bypass that DACL, is disabled until the
// test ends.
func startUnopenableProcess(t *testing.T) uint32 {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	disableDebugPrivilege(t)
	// Deny SYNCHRONIZE (0x100000) and PROCESS_QUERY_LIMITED_INFORMATION
	// (0x1000); allow the rest.
	sddl := fmt.Sprintf("D:(D;;0x101000;;;%s)(A;;GA;;;%s)", user.User.Sid, user.User.Sid)
	descriptor, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(executable, "-test.run=^$")
	cmd.SysProcAttr = &syscall.SysProcAttr{ProcessAttributes: &syscall.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(syscall.SecurityAttributes{})),
		SecurityDescriptor: uintptr(unsafe.Pointer(descriptor)),
	}}
	err = cmd.Start()
	runtime.KeepAlive(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Wait() })
	return uint32(cmd.Process.Pid)
}

// disableDebugPrivilege disables SeDebugPrivilege in this process's token,
// if it holds it, and restores its state when the test ends.
func disableDebugPrivilege(t *testing.T) {
	t.Helper()
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = token.Close() })
	var debug windows.LUID
	if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr("SeDebugPrivilege"), &debug); err != nil {
		t.Fatal(err)
	}

	disabled := windows.Tokenprivileges{PrivilegeCount: 1, Privileges: [1]windows.LUIDAndAttributes{{Luid: debug}}}
	var previous windows.Tokenprivileges
	var size uint32
	err := windows.AdjustTokenPrivileges(token, false, &disabled, uint32(unsafe.Sizeof(previous)), &previous, &size)
	if err != nil && !errors.Is(err, windows.ERROR_NOT_ALL_ASSIGNED) {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.AdjustTokenPrivileges(token, false, &previous, 0, nil, nil) })
}

// TestWindowsUnusableInheritedHandleFailsPreparation passes each inherited
// handle as a value that names no open handle: preparation fails instead
// of going on without the handle.
func TestWindowsUnusableInheritedHandleFailsPreparation(t *testing.T) {
	// A handle is a multiple of 4 in a table far smaller than this.
	const unusable = "2147483644"
	for _, variable := range []string{carrierDescriptorVariable, folderDescriptorVariable, childPreparationVariable} {
		t.Run(variable, func(t *testing.T) {
			t.Setenv(variable, unusable)
			t.Setenv(carrierAllowanceVariable, "1s")
			_, stop, err := PrepareChild()
			if err == nil {
				stop()
			}
			if !errors.Is(err, windows.ERROR_INVALID_HANDLE) {
				t.Fatalf("PrepareChild() error = %v, want an invalid handle", err)
			}
		})
	}
}

// TestWindowsListingChildHoldsOwnerLock releases the carrier's lock while
// its child runs: the owner lock stays held until the child has exited.
func TestWindowsListingChildHoldsOwnerLock(t *testing.T) {
	child, owner := startWindowsCarrierTest(t, "wait-for-carrier", 5*time.Second)
	path := owner.file.Name()
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}

	contender, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer contender.Close()
	if err := lockNonblocking(contender, true); !errors.Is(err, ErrLockHeld) {
		if err == nil {
			_ = unlock(contender)
		}
		t.Fatalf("acquire after parent release = %v, want ErrLockHeld", err)
	}

	if err := child.Stop(); err != nil {
		t.Fatal(err)
	}
	waitWindowsCarrierTest(t, child)
	if err := lockNonblocking(contender, true); err != nil {
		t.Fatalf("acquire after child exit: %v", err)
	}
	if err := unlock(contender); err != nil {
		t.Fatal(err)
	}
}

func startWindowsCarrierTest(t *testing.T, role string, allowance time.Duration) (*InventoryChild, *Lock) {
	t.Helper()
	t.Setenv(childRoleVariable, role)
	directory := t.TempDir()
	owner, err := CreateLock(filepath.Join(directory, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })
	folder, err := os.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()

	ready, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ready.Close()
	if err := ready.SetDeadline(time.Now().Add(waitLimit)); err != nil {
		t.Fatal(err)
	}
	listing := Listing{Source: ready.Addr().String(), Output: directory, Report: filepath.Join(directory, "report")}
	child, err := startChild(listing, thisChild(t), os.Stderr, owner, folder, allowance)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = child.Kill()
		waitWindowsCarrierTest(t, child)
	})
	connection, err := ready.Accept()
	if err != nil {
		t.Fatalf("child never reached carrier wait: %v", err)
	}
	_ = connection.Close()
	return child, owner
}

func waitWindowsCarrierTest(t *testing.T, child *InventoryChild) {
	t.Helper()
	select {
	case <-child.Done():
	case <-time.After(waitLimit):
		t.Fatal("child did not exit")
	}
}

// TestWindowsListingKeepsItsWorkspaceAfterPreparation checks where Swath
// commits the dataset when a home junction changes after preparation.
func TestWindowsListingKeepsItsWorkspaceAfterPreparation(t *testing.T) {
	home := t.TempDir()
	replacement := t.TempDir()
	link := filepath.Join(t.TempDir(), "home")
	testtemp.DirectoryLink(t, home, link)

	workspace, err := OpenWorkspace(link, "inventories", "storage")
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()
	files := workspace.Files("inventory")
	ownership, err := workspace.CreateOwnership(files)
	if err != nil {
		t.Fatal(err)
	}
	defer ownership.Abandon()

	address := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
	barrier, err := net.ListenTCP("tcp4", address)
	if err != nil {
		t.Fatal(err)
	}
	defer barrier.Close()
	if err := barrier.SetDeadline(time.Now().Add(waitLimit)); err != nil {
		t.Fatal(err)
	}
	t.Setenv(childRoleVariable, "hold-before-listing")
	t.Setenv("SWATHLIST_TEST_LISTING_BARRIER", barrier.Addr().String())

	originalWorkspace := filepath.Join(home, "inventories", "storage")
	replacementWorkspace := filepath.Join(replacement, "inventories", "storage")
	if err := os.MkdirAll(replacementWorkspace, 0o700); err != nil {
		t.Fatal(err)
	}
	child, err := workspace.StartInventory(files, 1, FilesystemListing(t.TempDir()), thisChild(t), ownership, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = child.Kill()
		waitWindowsCarrierTest(t, child)
	}()

	connection, err := barrier.Accept()
	if err != nil {
		t.Fatalf("listing child never reached the post-preparation barrier: %v", err)
	}
	defer connection.Close()
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, replacement, link)
	if _, err := connection.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}

	waitWindowsCarrierTest(t, child)
	if _, err := os.Stat(filepath.Join(replacementWorkspace, files.FolderName(), manifestName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replacement workspace dataset manifest: stat error = %v, want it absent", err)
	}
	if end, err := child.End(); err != nil || end.Err != nil || end.Result.Status != swath.ListCompleted {
		log, _ := os.ReadFile(filepath.Join(originalWorkspace, files.logName(1)))
		t.Fatalf("listing did not complete: (%+v, %v)\n%s", end, err, log)
	}
	if _, err := os.Stat(filepath.Join(originalWorkspace, files.FolderName(), manifestName)); err != nil {
		t.Fatalf("original workspace dataset manifest: %v", err)
	}
}

func runListingAfterRelease() int {
	ctx, stop, err := PrepareChild()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer stop()
	listing, err := ReadListing(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	connection, err := net.DialTimeout("tcp", os.Getenv("SWATHLIST_TEST_LISTING_BARRIER"), waitLimit)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer connection.Close()
	if err := connection.SetReadDeadline(time.Now().Add(waitLimit)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var release [1]byte
	if _, err := io.ReadFull(connection, release[:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return RunListing(ctx, listing, os.Stdout, os.Stderr)
}

// TestWindowsOwnerOutlivesKilledCarrierUntilChildExits kills a carrier
// while its listing child is held before it prepares. No opener takes the
// owner lock before the child's process handle signals its exit. While a
// second handle to the child's job keeps the child alive, the carrier's own
// lock is free and the owner lock still is not; without that handle, the
// carrier's death, while it still waits for the child's preparation, ends
// the child.
func TestWindowsOwnerOutlivesKilledCarrierUntilChildExits(t *testing.T) {
	t.Run("child kept alive", func(t *testing.T) {
		dir, child, job := startKilledCarrierTest(t, true)
		t.Cleanup(func() {
			if job != 0 {
				_ = job.Close()
			}
		})
		contender := openOwnerContender(t, dir)

		if state, err := windows.WaitForSingleObject(child, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) {
			t.Fatalf("child state after its carrier died = (%d, %v), want it running", state, err)
		}
		handle := windows.Handle(contender.Fd())
		if err := windows.LockFileEx(handle, windows.LOCKFILE_FAIL_IMMEDIATELY|windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{}); err != nil {
			t.Fatalf("lock byte after the carrier died = %v, want the carrier's lock gone with it", err)
		}
		if err := unlock(contender); err != nil {
			t.Fatal(err)
		}
		if err := lockNonblocking(contender, true); !errors.Is(err, ErrLockHeld) {
			if err == nil {
				_ = unlock(contender)
			}
			t.Fatalf("acquire while the child runs = %v, want ErrLockHeld", err)
		}

		closeErr := job.Close()
		job = 0
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		requireSignaled(t, child)
		if err := lockNonblocking(contender, true); err != nil {
			t.Fatalf("acquire after the child exited: %v", err)
		}
		if err := unlock(contender); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("carrier death ends child", func(t *testing.T) {
		dir, child, _ := startKilledCarrierTest(t, false)
		contender := openOwnerContender(t, dir)

		err := lockNonblocking(contender, true)
		switch {
		case err == nil:
			state, waitErr := windows.WaitForSingleObject(child, 0)
			_ = unlock(contender)
			if waitErr != nil || state != windows.WAIT_OBJECT_0 {
				t.Fatalf("owner lock taken while the child runs (child state %d, %v)", state, waitErr)
			}
		case !errors.Is(err, ErrLockHeld):
			t.Fatal(err)
		}

		requireSignaled(t, child)
		if err := lockNonblocking(contender, true); err != nil {
			t.Fatalf("acquire after the child exited: %v", err)
		}
		if err := unlock(contender); err != nil {
			t.Fatal(err)
		}
	})
}

// startKilledCarrierTest starts a carrier process (runCarrierRole) whose
// child holds before it prepares, and kills the carrier once the child
// runs. With keepJob, the child tells the carrier it has prepared, so the
// carrier reports the child's job, and a handle to that job is copied from
// the carrier before it dies; without it, the carrier dies waiting for the
// child's preparation. It returns the inventory's directory, a handle to
// the child's process, found as an opener finds it, and the copied job,
// which the caller closes.
func startKilledCarrierTest(t *testing.T, keepJob bool) (string, windows.Handle, childJob) {
	t.Helper()
	dir := t.TempDir()
	barrier, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer barrier.Close()

	role := "hold-before-preparation"
	if keepJob {
		role = "hold-unprepared"
	}
	carrier, reported := startCarrierProcess(t, dir, barrier, childRoleVariable+"="+role)

	var carrierJob windows.Handle
	if keepJob {
		carrierJob = windows.Handle(readCarrierReport(t, reported, "its child's job"))
	}
	connection, err := barrier.Accept()
	if err != nil {
		t.Fatalf("child never ran: %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })

	child, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, recordedChildID(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = windows.TerminateProcess(child, 1)
		_ = windows.CloseHandle(child)
	})
	var job windows.Handle
	if keepJob {
		process, err := windows.OpenProcess(windows.PROCESS_DUP_HANDLE, false, uint32(carrier.Process.Pid))
		if err != nil {
			t.Fatal(err)
		}
		err = windows.DuplicateHandle(process, carrierJob, windows.CurrentProcess(), &job, 0, false, windows.DUPLICATE_SAME_ACCESS)
		_ = windows.CloseHandle(process)
		if err != nil {
			t.Fatal(err)
		}
	}

	if err := carrier.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = carrier.Wait()
	return dir, child, childJob(job)
}

// TestWindowsCarrierDeathBeforeTheRecordEndsTheChild kills a carrier held
// after it created its listing child and before it recorded it: the child,
// in the carrier's job from its creation and never resumed, ends with the
// carrier without having run, and the owner lock is free.
func TestWindowsCarrierDeathBeforeTheRecordEndsTheChild(t *testing.T) {
	dir := t.TempDir()
	barrier, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer barrier.Close()
	carrier, reported := startCarrierProcess(t, dir, barrier,
		childRoleVariable+"=hold-before-preparation", carrierHoldVariable+"=created")
	pid := uint32(readCarrierReport(t, reported, "its created child"))
	child, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = windows.TerminateProcess(child, 1)
		_ = windows.CloseHandle(child)
	})

	if err := carrier.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = carrier.Wait()
	requireSignaled(t, child)
	if err := barrier.SetDeadline(time.Now()); err != nil {
		t.Fatal(err)
	}
	if connection, err := barrier.Accept(); err == nil {
		_ = connection.Close()
		t.Fatal("the child ran before it was recorded")
	}
	contender := openOwnerContender(t, dir)
	if err := lockNonblocking(contender, true); err != nil {
		t.Fatalf("acquire after the unrecorded child ended: %v", err)
	}
	if err := unlock(contender); err != nil {
		t.Fatal(err)
	}
}

// startCarrierProcess starts this test binary as a carrier
// (runCarrierRole) of an inventory in dir, with the environment variables
// given, its child's barrier at barrier, and its standard input held open
// until the test ends. It returns the carrier and its standard output.
func startCarrierProcess(t *testing.T, dir string, barrier *net.TCPListener, variables ...string) (*exec.Cmd, *bufio.Reader) {
	t.Helper()
	if err := barrier.SetDeadline(time.Now().Add(waitLimit)); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	carrier := exec.Command(executable, dir)
	carrier.Env = append(os.Environ(), testRoleVariable+"=carrier", preparationBarrierVariable+"="+barrier.Addr().String())
	carrier.Env = append(carrier.Env, variables...)
	carrier.Stderr = os.Stderr
	keepOpen, err := carrier.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	reported, err := carrier.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := carrier.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = carrier.Process.Kill()
		_ = carrier.Wait()
		_ = keepOpen.Close()
	})
	return carrier, bufio.NewReader(reported)
}

// readCarrierReport reads the number a carrier reports on its standard
// output (runCarrierRole).
func readCarrierReport(t *testing.T, reported *bufio.Reader, what string) uint64 {
	t.Helper()
	var value uint64
	line, err := reported.ReadString('\n')
	if _, scanErr := fmt.Sscan(line, &value); err != nil || scanErr != nil {
		t.Fatalf("carrier reported %q (%v, %v), want %s", line, err, scanErr, what)
	}
	return value
}

// recordedChildID reads the process ID of the listing child that the
// owner file in dir records, beside the lock byte its carrier holds.
func recordedChildID(t *testing.T, dir string) uint32 {
	t.Helper()
	owner, err := os.Open(filepath.Join(dir, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	var record [childRecordSize]byte
	if _, err := owner.ReadAt(record[:], childRecordOffset); err != nil {
		t.Fatalf("read the owner file's record of its child: %v", err)
	}
	return binary.LittleEndian.Uint32(record[:4])
}

// runCarrierRole takes the owner lock of an inventory in dir and starts a
// child in the role the test gave. Once the child has said it prepared, it
// reports the child's job on standard output. It waits to be killed. Held
// at its child's creation (carrierHoldVariable), it reports the child's
// process ID there instead and waits to be killed.
func runCarrierRole(dir string) int {
	owner, err := CreateLock(filepath.Join(dir, "owner"))
	if err != nil {
		return failRole(err)
	}
	defer owner.Close()
	folder, err := os.Open(dir)
	if err != nil {
		return failRole(err)
	}
	defer folder.Close()

	command, err := thisExecutable()
	if err != nil {
		return failRole(err)
	}
	if os.Getenv(carrierHoldVariable) == "created" {
		document, err := json.Marshal(Listing{Source: dir, Output: dir, Report: "report"})
		if err != nil {
			return failRole(err)
		}
		cmd, err := childCommand(command, document, os.Stderr)
		if err != nil {
			return failRole(err)
		}
		releaseFolder, err := anchorChild(cmd, folder)
		if err != nil {
			return failRole(err)
		}
		defer releaseFolder()
		lines, linesEnd, err := os.Pipe()
		if err != nil {
			return failRole(err)
		}
		defer lines.Close()
		defer linesEnd.Close()
		cmd.Stdout = linesEnd
		_, err = startOwnedChildWith(cmd, owner.file, func(created windows.ProcessInformation, _ *os.File) error {
			fmt.Printf("%d\n", created.ProcessId)
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(1)
			return nil
		})
		return failRole(err)
	}
	child, err := startChild(Listing{Source: dir, Output: dir, Report: "report"}, command, os.Stderr, owner, folder, orphanLimit)
	if err != nil {
		return failRole(err)
	}
	fmt.Printf("%d\n", child.owned.(windowsChild).childJob)
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

// holdBeforePreparation connects to the test's barrier and holds there,
// never preparing, until something ends it or orphanLimit has passed.
func holdBeforePreparation() int {
	connection, err := net.DialTimeout("tcp", os.Getenv(preparationBarrierVariable), waitLimit)
	if err != nil {
		return failRole(err)
	}
	defer connection.Close()
	_ = connection.SetReadDeadline(time.Now().Add(orphanLimit))
	_, _ = connection.Read(make([]byte, 1))
	return 1
}

func failRole(err error) int {
	fmt.Fprintln(os.Stderr, err)
	return 1
}

func openOwnerContender(t *testing.T, dir string) *os.File {
	t.Helper()
	contender, err := os.OpenFile(filepath.Join(dir, "owner"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = contender.Close() })
	return contender
}

// requireSignaled waits for the process handle to signal its exit.
func requireSignaled(t *testing.T, process windows.Handle) {
	t.Helper()
	state, err := windows.WaitForSingleObject(process, uint32(waitLimit/time.Millisecond))
	if err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("child did not exit (%d, %v)", state, err)
	}
}
