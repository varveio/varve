// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathlist

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	swathlocal "github.com/varveio/swath/source/local"
	"golang.org/x/sys/unix"

	"github.com/varveio/varve/internal/testtemp"
)

// The test binary plays the processes around an owner lock. startChild runs
// it as a listing child, the way varve does, in the role childRoleVariable
// names; the supervisor and the helper a child starts are selected by
// testRoleVariable.
const testRoleVariable = "SWATHLIST_TEST_ROLE"

// orphanLimit is how long a helper process that may be left behind lives
// when nothing releases it.
const orphanLimit = 2 * waitLimit

func runChildTests(m *testing.M) int {
	switch os.Getenv(testRoleVariable) {
	case "supervisor":
		return runSupervisorRole(os.Args[1])
	case "helper":
		waitForFileWithin(filepath.Join(os.Args[1], "release"), orphanLimit)
		return 0
	}

	return m.Run()
}

func TestOwnerLockOutlivesItsSupervisor(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { release(t, dir) })

	supervisor := exec.Command(testBinary(t), dir)
	supervisor.Env = append(os.Environ(), testRoleVariable+"=supervisor")
	supervisor.Stderr = os.Stderr
	if err := supervisor.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = supervisor.Process.Kill()
		_ = supervisor.Wait()
	})

	requireFile(t, filepath.Join(dir, "supervisor-ready"))
	childPID := readPID(t, filepath.Join(dir, "child-ready"))
	t.Cleanup(func() { _ = syscall.Kill(childPID, syscall.SIGKILL) })
	requireHeld(t, dir, "owner", true)
	requireHeld(t, dir, "supervisor", true)

	if err := supervisor.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = supervisor.Wait()

	requireHeld(t, dir, "supervisor", false)
	requireHeld(t, dir, "owner", true)
	requireFile(t, filepath.Join(dir, "carrier-gone"))

	release(t, dir)
	waitForHeld(t, dir, "owner", false)
}

func TestChildKeepsOwnerLockFromHelpers(t *testing.T) {
	for _, test := range []struct {
		mode       string
		heldByHelp bool
	}{
		{mode: "keep", heldByHelp: false},
		{mode: "leak", heldByHelp: true},
	} {
		t.Run(test.mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Cleanup(func() { release(t, dir) })

			owner, err := CreateLock(filepath.Join(dir, "owner"))
			if err != nil {
				t.Fatal(err)
			}

			child := startTestChild(t, "start-helper-"+test.mode, Listing{Source: dir, Output: dir, Report: "report"}, os.Stderr, owner)
			if err := owner.Close(); err != nil {
				t.Fatal(err)
			}
			waitChild(t, child)

			helperPID := readPID(t, filepath.Join(dir, "helper-started"))
			t.Cleanup(func() { _ = syscall.Kill(helperPID, syscall.SIGKILL) })
			requireHeld(t, dir, "owner", test.heldByHelp)

			release(t, dir)
			waitForHeld(t, dir, "owner", false)
		})
	}
}

func TestListingLeavesOwnerDescriptorAlone(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	for _, name := range []string{"a/one", "a/two", "b/three"} {
		path := filepath.Join(source, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	owner, err := CreateLock(filepath.Join(dir, "owner"))
	if err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	listing := Listing{Source: source, Output: filepath.Join(dir, "dataset"), Report: filepath.Join(dir, "report.json")}
	child := startTestChild(t, "run-swath", listing, &output, owner)
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	if end, err := waitChild(t, child); err != nil || end.Result.Status != swath.ListCompleted || end.Result.Class != "ok" || end.Err != nil {
		t.Fatalf("End() = (%+v, %v), want a completed listing; output:\n%s", end, err, output.String())
	}

	result, err := os.ReadFile(filepath.Join(dir, "result"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(result); got != "exit=0 descriptor=owner close-on-exec=true" {
		t.Fatalf("child result %q; output:\n%s", got, output.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "dataset", "manifest.json")); err != nil {
		t.Fatalf("swath did not publish the dataset: %v", err)
	}
	requireHeld(t, dir, "owner", false)
}

// runSupervisorRole takes both locks for an inventory in dir, starts a child
// holding the owner lock and following this process, and waits to be
// killed. Both locks stay referenced until it returns, so no finalizer
// closes them early.
func runSupervisorRole(dir string) int {
	owner, err := CreateLock(filepath.Join(dir, "owner"))
	if err != nil {
		return fail(err)
	}
	defer owner.Close()

	supervisor, err := CreateLock(filepath.Join(dir, "supervisor"))
	if err != nil {
		return fail(err)
	}
	defer supervisor.Close()

	folder, err := os.Open(dir)
	if err != nil {
		return fail(err)
	}
	defer folder.Close()
	if err := os.Setenv(childRoleVariable, "hold"); err != nil {
		return fail(err)
	}
	child, err := thisExecutable()
	if err != nil {
		return fail(err)
	}
	if _, err := startChild(Listing{Source: dir, Output: dir, Report: "report"}, child, os.Stderr, owner, folder, orphanLimit); err != nil {
		return fail(err)
	}

	if !waitForFileWithin(filepath.Join(dir, "child-ready"), waitLimit) {
		return fail(errors.New("child not ready"))
	}
	if err := writeReady(filepath.Join(dir, "supervisor-ready"), ""); err != nil {
		return fail(err)
	}

	time.Sleep(orphanLimit)
	return 0
}

// runChildRole plays a listing child in role, reading its document first.
// With no role it is RunChild.
func runChildRole(role string) int {
	if role == "" {
		return RunChild(os.Stdin, os.Stdout, os.Stderr)
	}

	listing, err := ReadListing(os.Stdin)
	if err != nil {
		return fail(err)
	}
	switch role {
	case "hold":
		return holdOwnerLock(listing.Output)
	case "start-helper-keep":
		return startHelper(listing.Output, "keep")
	case "start-helper-leak":
		return startHelper(listing.Output, "leak")
	case "run-swath":
		return runRealSwath(listing)
	case "wait-for-stop":
		return waitForStop(listing.Output)
	case "wait-for-release":
		return waitForRelease(listing.Output)
	case "deaf":
		return ignoreStop(listing.Output)
	case "cut-off":
		fmt.Print(`{"progress":{"RowsFetched":3}}` + "\n" + `{"end":{"status":1,"class":"ok"`)
		return 0
	case "silent":
		return 0
	case "not-a-message":
		fmt.Print("listing...\n" + `{"end":{"status":1,"class":"ok","exit_code":0,"resumable":false,"complete":true}}` + "\n")
		return 0
	case "end-then-garbage":
		fmt.Print(`{"end":{"status":3,"class":"fatal","cause":"access_denied","exit_code":1,"reasons":["source_denied"]}} garbage` + "\n")
		return 0
	case "progress-and-end":
		fmt.Print(`{"progress":{"RowsFetched":3},"end":{"status":3,"class":"fatal","cause":"access_denied","exit_code":1,"reasons":["source_denied"]}}` + "\n")
		return 0
	case "empty-end":
		fmt.Print(`{"end":{}}` + "\n")
		return 0
	case "end-by-command-line":
		fmt.Print(`{"end":{"by_command_line":true}}` + "\n")
		return 0
	case "completed-end":
		fmt.Print(`{"end":{"status":1,"class":"ok","exit_code":0,"resumable":false,"complete":true}}` + "\n")
		return 0
	case "babble":
		return babble(listing.Output)
	}

	return fail(fmt.Errorf("unknown child role %q", role))
}

// ignoreStop ignores SIGTERM, as a child slow to stop would, says it is
// ready in dir, and waits to be killed.
func ignoreStop(dir string) int {
	signal.Ignore(syscall.SIGTERM)
	if err := writeReady(filepath.Join(dir, "child-ready"), strconv.Itoa(os.Getpid())); err != nil {
		return fail(err)
	}
	time.Sleep(orphanLimit)
	return fail(errors.New("never killed"))
}

// babble ignores SIGTERM and a closed pipe, says so in dir, writes a line
// that is not a listing message, and goes on writing more than a pipe
// holds until it is killed.
func babble(dir string) int {
	signal.Ignore(syscall.SIGTERM, syscall.SIGPIPE)
	if err := writeReady(filepath.Join(dir, "child-ready"), strconv.Itoa(os.Getpid())); err != nil {
		return fail(err)
	}
	fmt.Println("listing...")
	chunk := bytes.Repeat([]byte("x"), 64<<10)
	deadline := time.Now().Add(orphanLimit)
	for time.Now().Before(deadline) {
		_, _ = os.Stdout.Write(chunk)
	}
	return fail(errors.New("never killed"))
}

// waitForStop prepares the child as RunChild does, says it is ready in
// dir, and once its context has ended writes the end line of a listing
// that was canceled.
func waitForStop(dir string) int {
	ctx, stop, err := PrepareChild()
	if err != nil {
		return fail(err)
	}
	defer stop()

	if err := writeReady(filepath.Join(dir, "child-ready"), strconv.Itoa(os.Getpid())); err != nil {
		return fail(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(orphanLimit):
		return fail(errors.New("never asked to stop"))
	}
	writer := &lineWriter{output: os.Stdout}
	writer.write(childLine{End: &endLine{Status: swath.ListCanceled, Class: "terminated", ExitCode: 143, Resumable: true}})
	return 143
}

// holdOwnerLock keeps the inherited owner lock until dir/release exists,
// noting its carrier's end (FollowCarrier) instead of stopping, as a child
// slow to stop would.
func holdOwnerLock(dir string) int {
	followed, _ := FollowCarrier(context.Background())
	keepOwnerLockFromHelpers()

	go func() {
		<-followed.Done()
		_ = os.WriteFile(filepath.Join(dir, "carrier-gone"), nil, 0o600)
	}()

	if err := writeReady(filepath.Join(dir, "child-ready"), strconv.Itoa(os.Getpid())); err != nil {
		return fail(err)
	}

	waitForFileWithin(filepath.Join(dir, "release"), orphanLimit)
	return 0
}

// startHelper starts a helper process, as swath starts a credential command,
// and exits at once. With mode "keep" it first does what the listing child
// (PrepareChild) does; with "leak" it does not, showing that the helper would
// inherit the lock.
func startHelper(dir, mode string) int {
	if mode == "keep" {
		keepOwnerLockFromHelpers()
	}

	executable, err := os.Executable()
	if err != nil {
		return fail(err)
	}

	helper := exec.Command(executable, dir)
	helper.Env = append(os.Environ(), testRoleVariable+"=helper")
	if err := helper.Start(); err != nil {
		return fail(err)
	}

	if err := writeReady(filepath.Join(dir, "helper-started"), strconv.Itoa(helper.Process.Pid)); err != nil {
		return fail(err)
	}

	return 0
}

// runRealSwath runs listing as RunChild does, then records its exit code
// and whether descriptor 3 is still the owner lock file and still
// close-on-exec.
func runRealSwath(listing Listing) int {
	ctx, stop, err := PrepareChild()
	if err != nil {
		return fail(err)
	}
	defer stop()
	code := RunListing(ctx, listing, os.Stdout, os.Stderr)
	dir := filepath.Dir(listing.Output)

	descriptor := "other"
	var inherited, lockFile syscall.Stat_t
	if syscall.Fstat(ownerDescriptor, &inherited) == nil && syscall.Stat(filepath.Join(dir, "owner"), &lockFile) == nil && inherited.Dev == lockFile.Dev && inherited.Ino == lockFile.Ino {
		descriptor = "owner"
	}

	flags, err := unix.FcntlInt(ownerDescriptor, unix.F_GETFD, 0)
	closeOnExec := err == nil && flags&unix.FD_CLOEXEC != 0

	result := fmt.Sprintf("exit=%d descriptor=%s close-on-exec=%t", code, descriptor, closeOnExec)
	if err := os.WriteFile(filepath.Join(dir, "result"), []byte(result), 0o600); err != nil {
		return fail(err)
	}

	return code
}

// startTestChild starts a listing child in role, anchored to a folder of
// its own, and kills it when the test ends, whatever the test's outcome.
func startTestChild(t *testing.T, role string, listing Listing, log io.Writer, owner *Lock) *InventoryChild {
	t.Helper()

	t.Setenv(childRoleVariable, role)
	folder, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	child, err := startChild(listing, thisChild(t), log, owner, folder, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Kill() })

	return child
}

// waitChild returns how the child said its listing ended, failing the test
// when it is not done within waitLimit.
func waitChild(t *testing.T, child *InventoryChild) (ListingEnd, error) {
	t.Helper()

	select {
	case <-child.Done():
		return child.End()
	case <-time.After(waitLimit):
		_ = child.Kill()
		t.Fatalf("child did not exit within %s", waitLimit)
		return ListingEnd{}, nil
	}
}

func testBinary(t *testing.T) string {
	t.Helper()

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	return executable
}

func requireHeld(t *testing.T, dir, name string, want bool) {
	t.Helper()

	held, err := ProbeLock(filepath.Join(dir, name))
	if err != nil || held != want {
		t.Fatalf("ProbeLock(%s) = (%v, %v), want held=%v", name, held, err, want)
	}
}

func waitForHeld(t *testing.T, dir, name string, want bool) {
	t.Helper()

	deadline := time.Now().Add(waitLimit)
	for time.Now().Before(deadline) {
		if held, err := ProbeLock(filepath.Join(dir, name)); err == nil && held == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}

	requireHeld(t, dir, name, want)
}

func requireFile(t *testing.T, path string) {
	t.Helper()

	if !waitForFileWithin(path, waitLimit) {
		t.Fatalf("%s did not appear within %s", path, waitLimit)
	}
}

func readPID(t *testing.T, path string) int {
	t.Helper()

	requireFile(t, path)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		t.Fatalf("pid file %s: %v", path, err)
	}

	return pid
}

func release(t *testing.T, dir string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o600); err != nil && !os.IsNotExist(err) {
		t.Error(err)
	}
}

// writeReady publishes content at path by renaming a complete temporary
// file into place, so a reader that sees path sees all of content.
func writeReady(path, content string) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, []byte(content), 0o600); err != nil {
		return err
	}

	return os.Rename(temporary, path)
}

func waitForFileWithin(path string, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}

	return false
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, err)
	return 1
}

// waitForRelease prepares the child as RunChild does, says it is ready in
// dir, and writes the end line of a listing that completed once a release
// file appears in dir, or of one that was canceled if its context ended
// first.
func waitForRelease(dir string) int {
	ctx, stop, err := PrepareChild()
	if err != nil {
		return fail(err)
	}
	defer stop()

	if err := writeReady(filepath.Join(dir, "child-ready"), strconv.Itoa(os.Getpid())); err != nil {
		return fail(err)
	}
	released := make(chan bool, 1)
	go func() { released <- waitForFileWithin(filepath.Join(dir, "release"), orphanLimit) }()

	writer := &lineWriter{output: os.Stdout}
	select {
	case <-ctx.Done():
	case ok := <-released:
		if !ok {
			return fail(errors.New("never released"))
		}
		if ctx.Err() == nil {
			writer.write(childLine{End: &endLine{Status: swath.ListCompleted, Class: "ok", Complete: true}})
			return 0
		}
	}
	writer.write(childLine{End: &endLine{Status: swath.ListCanceled, Class: "terminated", ExitCode: 143, Resumable: true}})
	return 143
}

// TestStopEndsTheChild stops a listing child as a cancel does: SIGTERM
// ends the child's context (PrepareChild), and the child ends with its
// end line, a listing that was canceled.
func TestStopEndsTheChild(t *testing.T) {
	dir := t.TempDir()
	owner, err := CreateLock(filepath.Join(dir, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()

	child := startTestChild(t, "wait-for-stop", Listing{Source: dir, Output: dir, Report: "report"}, os.Stderr, owner)
	requireFile(t, filepath.Join(dir, "child-ready"))
	if err := child.Stop(); err != nil {
		t.Fatal(err)
	}

	end, err := waitChild(t, child)
	if err != nil || end.Result.Status != swath.ListCanceled || end.Err == nil {
		t.Fatalf("End() = (%+v, %v), want a canceled listing", end, err)
	}
}

// TestAKilledChildIsLost kills a listing child that does not stop when
// asked: it said nothing of how its listing ended, so its end is
// ErrListingLost, saying how it ended.
func TestAKilledChildIsLost(t *testing.T) {
	dir := t.TempDir()
	owner, err := CreateLock(filepath.Join(dir, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()

	child := startTestChild(t, "deaf", Listing{Source: dir, Output: dir, Report: "report"}, os.Stderr, owner)
	requireFile(t, filepath.Join(dir, "child-ready"))
	if err := child.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-child.Done():
		t.Fatal("the deaf child ended when asked to stop")
	case <-time.After(200 * time.Millisecond):
	}
	if err := child.Kill(); err != nil {
		t.Fatal(err)
	}

	_, err = waitChild(t, child)
	if !errors.Is(err, ErrListingLost) || !strings.Contains(err.Error(), "signal: killed") {
		t.Fatalf("End() error = %v, want ErrListingLost of a killed child", err)
	}
}

// TestAChildThatEndsMidDocumentIsLost ends a listing child, with exit
// status 0, before its end line is whole, before it writes one, and after
// a line that is not a listing message: an end with more after it on its
// line, a line that is both progress and an end, an end with no status, a
// fresh listing's end that says it was a resume, and a resume's end that
// says it was a fresh listing. Each is ErrListingLost, never a listing
// that completed or failed as the malformed end says. A child that ends
// after a line that is not a message may be killed for it first
// (TestAChildThatKeepsWritingIsKilled), so only the others must say they
// exited with status 0.
func TestAChildThatEndsMidDocumentIsLost(t *testing.T) {
	for _, test := range []struct {
		role        string
		resume      bool
		notAMessage bool
	}{
		{role: "cut-off"},
		{role: "silent"},
		{role: "not-a-message", notAMessage: true},
		{role: "end-then-garbage", notAMessage: true},
		{role: "progress-and-end", notAMessage: true},
		{role: "empty-end", notAMessage: true},
		{role: "end-by-command-line", notAMessage: true},
		{role: "completed-end", resume: true, notAMessage: true},
	} {
		t.Run(test.role, func(t *testing.T) {
			dir := t.TempDir()
			owner, err := CreateLock(filepath.Join(dir, "owner"))
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close()

			listing := Listing{Source: dir, Output: dir, Report: "report"}
			if test.resume {
				listing = Listing{Resume: true, Output: dir, Report: "report"}
			}
			child := startTestChild(t, test.role, listing, os.Stderr, owner)
			end, err := waitChild(t, child)
			if !errors.Is(err, ErrListingLost) || end.Result.Status != 0 || end.Err != nil {
				t.Fatalf("End() = (%+v, %v), want ErrListingLost", end, err)
			}
			if errors.Is(err, errNotAMessage) != test.notAMessage {
				t.Fatalf("End() error = %v, want a line that is not a message: %v", err, test.notAMessage)
			}
			if !test.notAMessage && !strings.Contains(err.Error(), "exited with status 0") {
				t.Fatalf("End() error = %v, want a child that exited with status 0", err)
			}
		})
	}
}

// TestAChildThatKeepsWritingIsKilled reads a listing child that writes a
// line that is not a listing message, then more than its pipe holds, and
// ignores SIGTERM: without Stop or Kill from the test, it is killed, its
// end is ErrListingLost, and the owner lock it inherited is released.
func TestAChildThatKeepsWritingIsKilled(t *testing.T) {
	dir := t.TempDir()
	owner, err := CreateLock(filepath.Join(dir, "owner"))
	if err != nil {
		t.Fatal(err)
	}

	child := startTestChild(t, "babble", Listing{Source: dir, Output: dir, Report: "report"}, os.Stderr, owner)
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	requireFile(t, filepath.Join(dir, "child-ready"))

	_, err = waitChild(t, child)
	if !errors.Is(err, ErrListingLost) || !errors.Is(err, errNotAMessage) || !strings.Contains(err.Error(), "signal: killed") {
		t.Fatalf("End() error = %v, want ErrListingLost of a child killed for a line that is not a message", err)
	}
	requireHeld(t, dir, "owner", false)
}

func TestCommittedPartialListingKeepsHeldRootVolumeID(t *testing.T) {
	root := testtemp.ResolvedDir(t)
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if _, err := os.ReadDir(locked); !errors.Is(err, os.ErrPermission) {
		t.Skipf("test requires an unreadable directory, got %v", err)
	}

	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	want := swathlocal.VolumeID{Kind: swathlocal.VolumeIDFSUUID, Value: "11111111-1111-4111-8111-111111111111"}
	readVolumeID := func(_ context.Context, opened *os.File) (*swathlocal.VolumeID, error) {
		info, err := opened.Stat()
		if err != nil || !os.SameFile(info, rootInfo) {
			t.Fatalf("probe did not receive the listing root: %v", err)
		}
		return &want, nil
	}

	listing := FilesystemListing(root)
	listing.Output = filepath.Join(t.TempDir(), "listing")
	var lines, log bytes.Buffer
	if code := runListing(t.Context(), listing, &lines, &log, readVolumeID); code != 3 {
		t.Fatalf("listing exit = %d, want 3: %s", code, &log)
	}
	requireFile(t, filepath.Join(listing.Output, "manifest.json"))

	end, err := readEnd(&lines, false)
	if err != nil || end.Result.Status != swath.ListFailed {
		t.Fatalf("listing end = %+v (%v), want ListFailed", end, err)
	}
	if end.VolumeID == nil || *end.VolumeID != want {
		t.Fatalf("committed partial listing volume ID = %v, want %+v", end.VolumeID, want)
	}
}

// TestAChildGivenNoEnvironmentHasNoneOfThisProcesss starts env(1) as a
// child whose command names no environment, in a process that holds a
// variable of its own: the child's environment is what childEnvironment
// adds, and nothing of this process's, as exec would give a command with
// none.
func TestAChildGivenNoEnvironmentHasNoneOfThisProcesss(t *testing.T) {
	program, err := exec.LookPath("env")
	if err != nil {
		t.Skipf("no env program here: %v", err)
	}
	t.Setenv("VARVE_TEST_PARENT_SECRET", "kept-out")

	command, err := childCommand(Command{Path: program}, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	printed, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(printed)); len(got) != 1 || got[0] != ignoreEndpointEnvironment {
		t.Fatalf("the child's environment = %q, want only %s", got, ignoreEndpointEnvironment)
	}
}
