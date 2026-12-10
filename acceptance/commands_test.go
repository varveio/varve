// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/rogpeppe/go-internal/diff"
	"github.com/rogpeppe/go-internal/testscript"
)

// run is what the varve lines of one scenario leave for its later lines.
type run struct {
	exit       int              // the exit code of the last varve that ended
	exited     bool             // exit is a code that varve chose itself
	background *backgroundVarve // the varve started with "&" and not yet interrupted
	tee        string           // the address the next varve line's standard output is also sent to
	undo       []undoStep       // what deny and hold changed and the end still reverses, in order
	undoing    bool             // the end of the scenario is to reverse undo
	t          testscript.T     // the scenario's test, which a failed undo fails
}

// runKey is the key of a scenario's run among its testscript values.
type runKey struct{}

// current returns the run of the scenario ts, which isolate created.
func current(ts *testscript.TestScript) *run {
	return ts.Value(runKey{}).(*run)
}

// varve is the script command "varve", which runs the binary under test in
// the scenario's directory with the variables environment returns, and with
// what the last stdin command read as its standard input. After a tee
// line, what the binary writes to standard output is also sent to the
// address of that line, as it is written.
//
// "varve ..." waits for the binary, keeps its output for the stdout and
// stderr commands and its exit code for status, and expects exit code 0;
// "! varve ..." expects a code above 0. A binary that cannot be started, or
// that does not exit by itself, fails either form.
//
// "varve ... &" starts the binary and does not wait. The interrupt command
// ends it and checks its exit; a binary still running when the scenario
// ends is killed.
func (h *harness) varve(ts *testscript.TestScript, neg bool, args []string) {
	state := current(ts)
	state.exited = false

	background := len(args) > 0 && args[len(args)-1] == "&"
	if background {
		args = args[:len(args)-1]
	}

	cmd := varveProcess(h.ctx, h.bin, ts.MkAbs("."), h.environment(ts), args...)
	// Without a limit, a process that varve started and that outlives it
	// would keep the harness reading its output for as long as it runs.
	cmd.WaitDelay = h.pipeLimit
	if h.scenarios[ts.Name()].stdin {
		cmd.Stdin = strings.NewReader(h.standardInput(ts))
	}
	// Asked for after standardInput, whose relay would otherwise leave its
	// own output to be taken for varve's.
	stdout, stderr := ts.Stdout(), ts.Stderr()

	address := state.tee
	state.tee = ""

	if background {
		switch {
		case neg:
			ts.Fatalf("the exit of a varve in the background is checked where it ends: write ! interrupt")
		case address != "":
			ts.Fatalf("tee is for a varve line that runs to its end: this one ends in &")
		}
		startBackground(ts, state, cmd)
		return
	}

	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if address == "" {
		h.settle(ts, state, neg, cmd.Run())
		return
	}

	reader, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		ts.Fatalf("tee: nothing reads at %s: %v", address, err)
	}
	// Closed once varve has ended: the reader then has all of it.
	defer reader.Close()
	// Closed at the suite's deadline too: a reader that stops taking the
	// output would otherwise hold a write to it, and the line, open.
	stop := context.AfterFunc(h.ctx, func() { _ = reader.Close() })
	defer stop()

	sent := &teed{reader: reader}
	cmd.Stdout = io.MultiWriter(stdout, sent)
	err = cmd.Run()
	if sent.err != nil && h.ctx.Err() == nil {
		ts.Fatalf("tee: the reader at %s did not take all of the output: %v", address, sent.err)
	}
	h.settle(ts, state, neg, err)
}

// teed sends the standard output of a varve to the reader of a tee line.
// Its Write never fails, so that the scenario has the whole output
// whatever the reader does: err keeps the first failure for the varve line.
type teed struct {
	reader io.Writer
	err    error
}

func (t *teed) Write(output []byte) (int, error) {
	if t.err == nil {
		_, t.err = t.reader.Write(output)
	}

	return len(output), nil
}

// tee is the script command "tee host:port", which gives the next varve
// line, and that line only, a reader: what its varve writes to standard
// output is also sent to the TCP address, as it is written and before the
// varve ends. A program of the scenario's that listens there can so hold
// back what the varve waits for until the varve has printed what it should
// have printed by then. The stdout command reads the same output after the
// line as it does without tee.
//
// The varve line fails when nothing accepts a connection at the address,
// when the reader does not take what it is sent, and when the line ends
// in "&".
func tee(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: tee host:port")
	}

	current(ts).tee = args[0]
}

// standardInput returns what the scenario's last stdin command read, and
// leaves nothing of it for the next command. testscript gives that text only
// to a program it starts itself, so the harness has it start this test
// binary as a relay that prints what it reads.
func (h *harness) standardInput(ts *testscript.TestScript) string {
	if err := ts.Exec(h.relay, relayArgument); err != nil {
		ts.Fatalf("cannot read the scenario's standard input: %v", err)
	}

	input := ts.ReadFile("stdout")
	if input != "" {
		ts.Logf("[the output above is the standard input of this varve]")
	}

	return input
}

// settle ends a varve line whose process has ended, where err is what
// waiting for the process returned: it keeps the exit code for status, and
// fails the scenario unless the code is 0, or above 0 when neg is set.
func (h *harness) settle(ts *testscript.TestScript, state *run, neg bool, err error) {
	code, err := exitCode(h.ctx, err)
	if err != nil {
		ts.Fatalf("%v", err)
	}
	state.exit = code
	state.exited = true

	switch {
	case code == 0 && neg:
		ts.Fatalf("varve succeeded; the scenario expects it to fail")
	case code != 0 && !neg:
		ts.Fatalf("varve failed with exit code %d; the scenario expects it to succeed", code)
	}
}

// exitCode returns the code a varve process exited with, where err is what
// waiting for it returned and ctx is the context that kills it. It returns
// an error when the process did not choose a code: it never ran, a signal
// ended it, or the harness killed it.
func exitCode(ctx context.Context, err error) (int, error) {
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		// Asked first: on Windows a killed process has exit code 1, which
		// nothing else here tells from a failure varve reported itself.
		return 0, errors.New("varve was still running at the suite's deadline and was killed")
	case err == nil || errors.Is(err, exec.ErrWaitDelay):
		// ErrWaitDelay is of a varve that exited with code 0 while a
		// process it started still held its output open.
		return 0, nil
	case !errors.As(err, &exit):
		return 0, fmt.Errorf("varve did not run: %v", err)
	case exit.ExitCode() <= 0:
		// A signal ended it: a crash, or an interrupt it does not handle.
		return 0, fmt.Errorf("varve did not exit by itself: %v", err)
	}

	return exit.ExitCode(), nil
}

// status is the script command "status code", which passes only when the
// last varve that ended, on a varve line or at interrupt, exited with
// exactly that code.
func status(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: status code")
	}
	want, err := strconv.Atoi(args[0])
	if err != nil {
		ts.Fatalf("usage: status code")
	}

	state := current(ts)
	switch {
	case !state.exited:
		if runtime.GOOS == "windows" {
			ts.Fatalf("there is no exit code to check: the last varve is still running")
		}
		ts.Fatalf("there is no exit code to check: the last varve is still running, or was killed")
	case state.exit != want:
		ts.Fatalf("varve exited with code %d; the scenario expects %d", state.exit, want)
	}
}

// backgroundVarve is a varve process that its scenario does not wait for.
type backgroundVarve struct {
	cmd    *exec.Cmd
	stdout bytes.Buffer  // complete once done is closed
	stderr bytes.Buffer  // complete once done is closed
	err    error         // what waiting for the process returned, once done is closed
	done   chan struct{} // closed when the process has ended
}

// ending says how a varve in the background came to its end.
type ending int

const (
	// endedItself is the end of a process that exited once it was
	// interrupted, so that its exit code is its answer to the interrupt.
	endedItself ending = iota

	// endedBefore is the end of a process that was not running any more
	// when it was to be interrupted.
	endedBefore

	// killedForInterrupt is the end of a process on a system that cannot
	// deliver the interrupt: its exit code says nothing.
	killedForInterrupt

	// killedLate is the end of a process that was interrupted and was
	// still running when the time limit passed.
	killedLate

	// interruptFailed leaves cleanup responsible for the background process.
	interruptFailed
)

// startBackground starts cmd for the scenario ts without waiting for it. Only
// one varve of a scenario runs in the background at a time.
func startBackground(ts *testscript.TestScript, state *run, cmd *exec.Cmd) {
	if state.background != nil {
		ts.Fatalf("a varve is already running in the background: interrupt it first")
	}

	started := &backgroundVarve{cmd: cmd, done: make(chan struct{})}
	cmd.Stdout = &started.stdout
	cmd.Stderr = &started.stderr
	prepareBackgroundInterrupt(cmd)
	if err := cmd.Start(); err != nil {
		ts.Fatalf("varve did not run: %v", err)
	}
	go func() {
		started.err = cmd.Wait()
		close(started.done)
	}()

	state.background = started
	// However the scenario ends, the process does not outlive it.
	ts.Defer(func() {
		if state.background != started {
			return
		}
		started.kill()
		ts.Logf("[the varve still in the background was killed]\n[stdout]\n%s[stderr]\n%s", &started.stdout, &started.stderr)
	})
}

// kill ends the process, if it is still running, and waits for its output.
func (b *backgroundVarve) kill() {
	_ = b.cmd.Process.Kill()
	<-b.done
}

// interrupt ends the process as Ctrl-C in a terminal would, where the system
// can do that, and returns how it ended. It waits for the process no longer
// than limit.
func (b *backgroundVarve) interrupt(ctx context.Context, limit time.Duration) (ending, error) {
	err := sendBackgroundInterrupt(ctx, b.cmd.Process)
	if err != nil {
		return b.finishFailedInterrupt(err)
	}

	timer := time.NewTimer(limit)
	defer timer.Stop()

	select {
	case <-b.done:
		return endedItself, nil
	case <-timer.C:
		b.kill()
		return killedLate, nil
	}
}

// finishFailedInterrupt tries to kill a process after a failed signal.
// A completed process can still have output that the waiter is draining.
func (b *backgroundVarve) finishFailedInterrupt(signalErr error) (ending, error) {
	if errors.Is(signalErr, os.ErrProcessDone) {
		<-b.done
		return endedBefore, nil
	}

	killErr := killAfterInterruptFailure(b.cmd.Process)
	switch {
	case errors.Is(killErr, os.ErrProcessDone):
		<-b.done
		return endedBefore, nil
	case killErr != nil:
		return interruptFailed, errors.Join(signalErr, killErr)
	default:
		<-b.done
		return killedForInterrupt, signalErr
	}
}

// interrupt is the script command "interrupt", which ends the varve that
// runs in the background and then stands for the varve line that started
// it: the stdout and stderr commands read the whole output of that varve,
// status reads its exit code, "interrupt" expects exit code 0 and
// "! interrupt" a code above 0. A varve that has already ended fails either
// form: its exit shows nothing of what it does when interrupted.
func (h *harness) interrupt(ts *testscript.TestScript, neg bool, args []string) {
	state := current(ts)
	started := state.background
	switch {
	case len(args) != 0:
		ts.Fatalf("usage: interrupt")
	case started == nil:
		ts.Fatalf("no varve is running in the background")
	}
	state.exited = false

	ended, err := started.interrupt(h.ctx, h.waitLimit)
	if ended == interruptFailed {
		ts.Fatalf("could not interrupt or kill varve: %v", err)
	}
	state.background = nil
	started.report(ts)

	switch ended {
	case endedBefore:
		ts.Fatalf("varve had ended before the interrupt (%v): interrupt is for a varve that is still running", started.cmd.ProcessState)
	case killedLate:
		ts.Fatalf("varve was still running %v after the interrupt and was killed", h.waitLimit)
	case killedForInterrupt:
		if runtime.GOOS == "windows" {
			ts.Fatalf("could not interrupt varve; it was killed: %v", err)
		}
		ts.Logf("[this system cannot interrupt a process: varve was killed, and its exit code is not checked]")
	case endedItself:
		h.settle(ts, state, neg, started.err)
	}
}

// report gives the output of the process, which has ended, to the stdout and
// stderr commands of the scenario ts.
func (b *backgroundVarve) report(ts *testscript.TestScript) {
	fmt.Fprint(ts.Stdout(), b.stdout.String())
	fmt.Fprint(ts.Stderr(), b.stderr.String())
}

// waitfor is the script command "waitfor file path", which waits until
// something is at the path, and "waitfor tcp host:port", which waits until
// a TCP connection to the address is accepted. Either fails after the
// harness's time limit, and as soon as the scenario's varve in the
// background has ended, since a varve that has exited will not get ready.
func (h *harness) waitfor(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 2 {
		ts.Fatalf("usage: waitfor file path, or waitfor tcp host:port")
	}

	var ready func() bool
	switch args[0] {
	case "file":
		path := ts.MkAbs(args[1])
		ready = func() bool {
			_, err := os.Lstat(path)
			return err == nil
		}
	case "tcp":
		ready = func() bool {
			conn, err := net.DialTimeout("tcp", args[1], time.Second)
			if err != nil {
				return false
			}
			_ = conn.Close()
			return true
		}
	default:
		ts.Fatalf("usage: waitfor file path, or waitfor tcp host:port")
	}

	// A nil channel never delivers: no varve runs in the background.
	var ended chan struct{}
	started := current(ts).background
	if started != nil {
		ended = started.done
	}

	limit := time.NewTimer(h.waitLimit)
	defer limit.Stop()
	retry := time.NewTicker(20 * time.Millisecond)
	defer retry.Stop()

	for !ready() {
		select {
		case <-retry.C:
		case <-ended:
			// What the varve did last may be what the scenario waits for.
			if ready() {
				return
			}
			current(ts).background = nil
			started.report(ts)
			if h.ctx.Err() != nil {
				ts.Fatalf("%s %s was not there at the suite's deadline", args[0], args[1])
			}
			ts.Fatalf("the varve in the background ended (%v) before %s %s was there", started.cmd.ProcessState, args[0], args[1])
		case <-limit.C:
			ts.Fatalf("%s %s was not there after %v", args[0], args[1], h.waitLimit)
		case <-h.ctx.Done():
			ts.Fatalf("%s %s was not there at the suite's deadline", args[0], args[1])
		}
	}
}

// freeport is the script command "freeport NAME", which sets the variable
// NAME to a TCP port of 127.0.0.1 that nothing was listening on a moment
// ago, for a scenario that chooses the port a varve listens on.
func freeport(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: freeport NAME")
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	ts.Check(err)
	port := listener.Addr().(*net.TCPAddr).Port
	ts.Check(listener.Close())

	ts.Setenv(args[0], strconv.Itoa(port))
}

// capture is the script command "capture NAME file [pattern]", which sets
// the variable NAME from the text of file, where "stdout" and "stderr" name
// the output of the last command. Without a pattern the text must be one
// line, which is the value. With one, the value is the first match of the
// regular expression in the text, or what the match's first parenthesized
// group holds if the pattern has a group. Capturing nothing fails.
func capture(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) < 2 || len(args) > 3 {
		ts.Fatalf("usage: capture NAME file [pattern]")
	}
	name, file := args[0], args[1]
	text := ts.ReadFile(file)

	var value string
	if len(args) == 3 {
		// The stdout, stderr and grep commands match line by line too.
		pattern, err := regexp.Compile(`(?m)` + args[2])
		ts.Check(err)

		match := pattern.FindStringSubmatch(text)
		if match == nil {
			ts.Fatalf("no match for %q in %s", args[2], file)
		}
		value = match[0]
		if len(match) > 1 {
			value = match[1]
		}
	} else {
		value = strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
		if strings.ContainsAny(value, "\r\n") {
			ts.Fatalf("%s is more than one line: give capture a pattern", file)
		}
	}
	if value == "" {
		ts.Fatalf("nothing to capture in %s", file)
	}

	ts.Setenv(name, value)
}

// empty is the script command "empty file", which passes only when file has
// no bytes at all, where "stdout" and "stderr" name the output of the last
// command.
func empty(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: empty file")
	}

	if text := ts.ReadFile(args[0]); text != "" {
		ts.Fatalf("%s is not empty: %q", args[0], text)
	}
}

// placeholder matches a name between two @ in an expected file, which
// cmpvars fills with the value of the variable of that name.
var placeholder = regexp.MustCompile(`@[A-Za-z_][A-Za-z0-9_]*@`)

// cmpvars is the script command "cmpvars file want NAME...", which passes
// only when file, where "stdout" and "stderr" name the output of the last
// command, is the text of want with each @NAME@ in it replaced by the value
// of the variable NAME. want is a file, as the second file of cmp is, and
// only it is changed: what the command printed is compared as it is. The
// placeholders are those of want as written, filled in one pass, so that a
// value is never read for one. Each NAME must be set and appear in want,
// and want may hold no other @NAME@, so that a placeholder nobody fills
// cannot pass.
func cmpvars(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) < 3 {
		ts.Fatalf("usage: cmpvars file want NAME...")
	}

	file, wantFile, names := args[0], args[1], args[2:]
	got := ts.ReadFile(file)
	written, err := os.ReadFile(ts.MkAbs(wantFile))
	if err != nil {
		ts.Fatalf("cannot read %s: %v", wantFile, err)
	}

	values := make(map[string]string, len(names))
	for _, name := range names {
		value := ts.Getenv(name)
		if value == "" {
			ts.Fatalf("%s is not set: capture it before cmpvars", name)
		}
		values[name] = value
	}

	filled := make(map[string]bool, len(names))
	unfilled := ""
	want := placeholder.ReplaceAllStringFunc(string(written), func(mark string) string {
		name := strings.Trim(mark, "@")
		if value, ok := values[name]; ok {
			filled[name] = true
			return value
		}
		if unfilled == "" {
			unfilled = mark
		}

		return mark
	})
	if unfilled != "" {
		ts.Fatalf("%s has %s, which no NAME of the line fills", wantFile, unfilled)
	}
	for _, name := range names {
		if !filled[name] {
			ts.Fatalf("%s has no @%s@", wantFile, name)
		}
	}

	if got != want {
		ts.Logf("%s", diff.Diff(file, []byte(got), wantFile, []byte(want)))
		ts.Fatalf("%s and %s differ", file, wantFile)
	}
}

// absent is the script command "absent path...", which passes only when
// nothing is at any of the paths: no file, no directory and no symbolic
// link, whether or not the link leads anywhere.
func absent(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) == 0 {
		ts.Fatalf("usage: absent path...")
	}

	for _, path := range args {
		_, err := os.Lstat(ts.MkAbs(path))
		switch {
		case err == nil:
			ts.Fatalf("%s exists", path)
		case !errors.Is(err, fs.ErrNotExist):
			ts.Fatalf("cannot tell whether %s exists: %v", path, err)
		}
	}
}
