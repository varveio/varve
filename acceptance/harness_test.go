// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
)

// The tests in this file are of the harness itself. They run scenarios
// written here against a stand-in for varve, testdata/standin, so that they
// hold whatever the real binary does.

// standInDir is the directory of the stand-in once it is built, which
// TestMain removes.
var standInDir string

// standIn builds the stand-in for varve on its first call and returns the
// binary's path.
var standIn = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "varve-stand-in-")
	if err != nil {
		return "", err
	}
	standInDir = dir

	path := filepath.Join(dir, "stand-in")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", path, "./testdata/standin").CombinedOutput(); err != nil {
		return "", fmt.Errorf("cannot build the stand-in: %v\n%s", err, output)
	}

	return path, nil
})

// outcome records how testscript ran one scenario.
type outcome struct {
	log    strings.Builder
	failed bool
}

// errEnded is the panic that ends a scenario run for an outcome, as
// runtime.Goexit ends a test.
var errEnded = errors.New("the scenario ended")

func (o *outcome) Skip(args ...any) {
	o.Log(args...)
	panic(errEnded)
}

func (o *outcome) Fatal(args ...any) {
	o.Log(args...)
	o.FailNow()
}

func (o *outcome) Parallel() {}

func (o *outcome) Log(args ...any) {
	fmt.Fprintln(&o.log, args...)
}

func (o *outcome) FailNow() {
	o.failed = true
	panic(errEnded)
}

func (o *outcome) Run(_ string, scenario func(testscript.T)) {
	defer func() {
		if ended := recover(); ended != nil && ended != errEnded {
			panic(ended)
		}
	}()

	scenario(o)
}

func (o *outcome) Verbose() bool {
	return false
}

// writeScenario writes script as the only scenario of a new directory, under
// the file name it is given, and returns the directory.
func writeScenario(t *testing.T, file, script string) string {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}

	return dir
}

// standInHarness returns the harness that runs script, as its only scenario,
// against the stand-in.
func standInHarness(t *testing.T, script string) *harness {
	t.Helper()

	bin, err := standIn()
	if err != nil {
		t.Fatal(err)
	}
	suite, err := newHarness(context.Background(), bin, writeScenario(t, "scenario.txtar", script))
	if err != nil {
		t.Fatalf("the preflight refuses the scenario: %v", err)
	}

	return suite
}

// runScenarios runs the harness's scenarios and returns testscript's log and
// whether one failed.
func runScenarios(suite *harness) (string, bool) {
	var ran outcome
	testscript.RunT(&ran, suite.params())

	return ran.log.String(), ran.failed
}

// mustFail fails the test unless the harness's scenario fails with want in
// testscript's log.
func mustFail(t *testing.T, suite *harness, want string) {
	t.Helper()

	log, failed := runScenarios(suite)
	if !failed {
		t.Fatalf("the scenario passes; it must fail with %q:\n%s", want, log)
	}
	if !strings.Contains(log, want) {
		t.Fatalf("the scenario fails without %q:\n%s", want, log)
	}
}

// passes fails the test unless script passes against the stand-in.
func passes(t *testing.T, script string) {
	t.Helper()

	if log, failed := runScenarios(standInHarness(t, script)); failed {
		t.Fatalf("the scenario fails:\n%s", log)
	}
}

// fails fails the test unless script fails against the stand-in with want in
// testscript's log.
func fails(t *testing.T, script, want string) {
	t.Helper()

	mustFail(t, standInHarness(t, script), want)
}

// refused fails the test unless the preflight refuses script with want in
// its one line.
func refused(t *testing.T, script, want string) {
	t.Helper()

	_, err := checkScenarioFiles(writeScenario(t, "scenario.txtar", script))
	if err == nil {
		t.Fatalf("the preflight accepts the scenario; it must refuse it with %q:\n%s", want, script)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("the preflight refuses the scenario with %q, not with %q", err, want)
	}
}

// accepted fails the test if the preflight refuses script.
func accepted(t *testing.T, script string) {
	t.Helper()

	if _, err := checkScenarioFiles(writeScenario(t, "scenario.txtar", script)); err != nil {
		t.Errorf("the preflight refuses the scenario: %v\n%s", err, script)
	}
}

// TestBinaryIsOnlyTheOneNamed shows that no scenario runs without a binary
// that VARVE_BIN names and the system can start.
func TestBinaryIsOnlyTheOneNamed(t *testing.T) {
	for _, value := range []string{
		"",
		filepath.Join(t.TempDir(), "no-such-varve.exe"),
		t.TempDir(),
	} {
		t.Setenv("VARVE_BIN", value)
		if bin, err := binaryUnderTest(context.Background(), t.TempDir()); err == nil {
			t.Errorf("VARVE_BIN=%q: the suite would run %s", value, bin)
		}
	}
}

// TestScenarioFileNames shows that an entry of the scenarios' directory that
// is not a scenario with a permitted name fails the whole suite.
func TestScenarioFileNames(t *testing.T) {
	const script = "varve version\n"

	for _, file := range []string{
		"Version.txtar",
		"two_words.txtar",
		"notes.md",
		"version.txt",
	} {
		if _, err := checkScenarioFiles(writeScenario(t, file, script)); err == nil {
			t.Errorf("%s: the preflight accepts the file", file)
		}
	}

	dir := writeScenario(t, "version.txtar", script)
	if err := os.Mkdir(filepath.Join(dir, "more"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := checkScenarioFiles(dir); err == nil {
		t.Error("the preflight accepts a directory among the scenarios")
	}
}

// TestPreflightRefuses shows, one malformed scenario a rule, that the
// preflight refuses what the README says it refuses.
func TestPreflightRefuses(t *testing.T) {
	for _, test := range []struct {
		rule   string
		script string
		want   string
	}{
		// The rules the harness had before it had commands of its own.
		{"a scenario runs the binary", "exec echo version\n", "must run the varve command"},
		{"a varve under a condition is not enough", "[unix] varve version\n", "must run the varve command"},
		{"exec varve", "varve version\nexec varve version\n", "exec varve runs whatever is on PATH"},
		{"exec varve in a directory", "varve version\nexec ../bin/varve.exe version\n", "exec varve runs whatever is on PATH"},
		{"exec varve in quotes", "varve version\nexec 'varve' version\n", "exec varve runs whatever is on PATH"},
		{"exec varve partly in quotes", "varve version\nexec var've' version\n", "exec varve runs whatever is on PATH"},
		{"exec varve before white space in quotes", "varve version\nexec 'bin/varve as/tool' version\n", "exec varve runs whatever is on PATH"},
		{"exec varve in a directory with white space", "varve version\nexec 'my tools/varve' version\n", "exec varve runs whatever is on PATH"},
		{"exec varve under a condition", "varve version\n[unix] ! exec varve\n", "exec varve runs whatever is on PATH"},
		{"exec varve with the system's suffix", "varve version\nexec varve$exe version\n", "without variables"},
		{"exec of a program from a variable", "varve version\nenv TOOL=varve\nexec $TOOL version\nstdout .\n", "without variables"},
		{"exec of a program from a captured variable", "varve version\ncapture TOOL tool.txt\nexec ${TOOL} version\n-- tool.txt --\nvarve\n", "without variables"},
		{"exec of a program that a variable completes", "varve version\nexec bin/var$END version\n", "without variables"},
		{"a varve that a variable may put in the background", "env AMP=&\nvarve serve $AMP\n", "must run the varve command"},
		{"a varve that an empty variable leaves in the background", "varve version &${UNSET}\n", "must run the varve command"},
		{"a varve that two variables may put in the background", "varve version $A'&'$B\n", "must run the varve command"},
		{"! exists", "varve version\n! exists gone\n", "use absent"},
		{"stop", "varve version\nstop\n", "stop is not allowed"},
		{"stop under a condition", "varve version\n[unix] stop done\n", "stop is not allowed"},
		{"a command in quotes", "'varve' version\n", "write the command's name"},
		{"a command from a variable", "varve version\n$command version\n", "write the command's name"},
		{"a command that expansion changes", "varve${ version\n", "write the command's name"},
		{"a condition from a variable", "varve version\n[$OS] varve version\n", "write the command's name"},
		{"a condition in quotes", "varve version\n'[unix]' varve version\n", "write the command's name"},
		{"a condition partly in quotes", "varve version\n[!'windows'] stop\n", "write the command's name"},
		{"a ! in quotes", "varve version\n'!' varve no-such-command\n", "write the command's name"},
		{"a command against a comment", "varve version\nvarve#comment\n", "put a space before the #"},
		{"a condition against a comment", "varve version\n[unix]#comment\n", "put a space before the #"},
		{"exec varve against a comment", "varve version\nexec varve# a comment\n", "put a space before the #"},
		{"exec varve in a directory with a #", "varve version\nexec tools#1/varve version\n", "put a space before the #"},
		{"white space of another kind before exec's varve", "varve version\nexec \vvarve version\n", "white space that is not a space or a tab"},
		{"white space of another kind in a condition", "varve version\n[unix\u00a0linux] varve version\n", "white space that is not a space or a tab"},
		{"a quote left open", "varve version\nexec echo 'version\n", "a quote is opened and not closed"},
		{"a file above the work directory", "varve version\n-- ../outside --\n", "inside its work directory"},
		{"a file at an absolute path", "varve version\n-- /tmp/outside --\n", "inside its work directory"},
		{"a file named with a variable", "varve version\n-- $HOME/outside --\n", "inside its work directory"},

		// Misuse of the commands the harness adds.
		{"status of nothing", "status 0\nvarve version\n", "status is the next command"},
		{"status of a varve still running", "varve serve &\nstatus 0\nvarve version\n", "status is the next command"},
		{"status after another command", "varve version\n! exec false\nstatus 0\n", "status is the next command"},
		{"status after another status", "varve version\nstatus 0\nstatus 0\n", "status is the next command"},
		{"status of a line that a condition may skip", "varve version\n[windows] ! varve no-such-command\nstatus 0\n", "every [condition] of the line it checks"},
		{"status under another condition than its line", "varve version\n[windows] ! varve no-such-command\n[!linux] status 2\n", "every [condition] of the line it checks"},
		{"status without a number", "varve version\nstatus ok\n", "usage: status"},
		{"status from a variable", "varve version\nstatus $code\n", "usage: status"},
		{"status negated", "varve version\n! status 1\n", "usage: status"},
		{"a varve in the background negated", "varve version\n! varve serve &\n", "write ! interrupt"},
		{"a varve in the background with a name", "varve version\nvarve serve &server&\n", "has no name"},
		{"interrupt of nothing", "varve version\ninterrupt\n", "interrupt follows"},
		{"interrupt with a name", "varve serve &\ninterrupt server\n", "usage: interrupt"},
		{"only a varve in the background", "varve serve &\ninterrupt\n", "must run the varve command"},
		{"waitfor something else", "varve version\nwaitfor http localhost\n", "usage: waitfor"},
		{"waitfor without a target", "varve version\nwaitfor file\n", "usage: waitfor"},
		{"waitfor negated", "varve version\n! waitfor file gone\n", "usage: waitfor"},
		{"fill of another kind", "varve version\nfill ones 10 a.bin\n", "usage: fill"},
		{"fill of a length from a variable", "varve version\nfill zeros $N a.bin\n", "usage: fill"},
		{"hardlink of one name", "varve version\nhardlink a.txt\n", "usage: hardlink"},
		{"sync of a path", "varve version\nsync lab\n", "usage: sync"},
		{"deny negated", "varve version\n! deny lab\n", "usage: deny FOLDER"},
		{"hold of two files", "varve version\nhold a.txt b.txt\n", "usage: hold FILE"},
		{"allocated with another flag", "varve version\nallocated -human lab\n", "usage: allocated"},
		{"freeport without a name", "varve version\nfreeport\n", "usage: freeport"},
		{"tee without an address", "varve version\ntee\n", "usage: tee"},
		{"tee negated", "varve version\n! tee 127.0.0.1:1\n", "usage: tee"},
		{"capture without a file", "varve version\ncapture ID\n", "usage: capture"},
		{"capture into a name from a variable", "varve version\ncapture $name stdout\n", "write the variable's name out"},
		{"env with a name from a variable", "varve version\nenv $name=1\n", "write the variable's name out"},
		{"env that names the binary", "varve version\nenv VARVE_BIN=/usr/bin/true\n", "cannot choose the binary"},
		{"capture that names the binary", "varve version\ncapture VARVE_BIN stdout\n", "cannot choose the binary"},
		{"empty negated", "varve version\n! empty stdout\n", "usage: empty"},
		{"empty of two files", "varve version\nempty stdout stderr\n", "usage: empty"},
		{"cmpvars without a name", "varve version\ncmpvars stdout want.txt\n", "usage: cmpvars"},
		{"cmpvars negated", "varve version\n! cmpvars stdout want.txt ID\n", "usage: cmpvars"},
		{"cmpvars with a name from a variable", "varve version\ncmpvars stdout want.txt $NAME\n", "write the variable's name out"},
		{"cmpvars with a name twice", "varve version\ncmpvars stdout want.txt ID ID\n", "names each variable once"},

		// The copies from $SCENARIO_HELPERS.
		{"a copy after the block", "cp $SCENARIO_HELPERS/du-total.sh a.sh\n\nvarve version\ncp $SCENARIO_HELPERS/lab-path.sh a.sh\n", "only in the block of copies"},
		{"a copy after another command", "varve version\ncp $SCENARIO_HELPERS/du-total.sh du-total.sh\n", "only in the block of copies"},
		{"a copy twice to one name", "cp $SCENARIO_HELPERS/du-total.sh a.sh\ncp $SCENARIO_HELPERS/du-total.sh a.sh\n\nvarve version\n", "a.sh is copied twice"},
		{"a copy out of the work directory", "cp $SCENARIO_HELPERS/du-total.sh ../du-total.sh\n\nvarve version\n", "where NAME has no directory"},
		{"a copy into a folder", "cp $SCENARIO_HELPERS/du-total.sh bin/du-total.sh\n\nvarve version\n", "where NAME has no directory"},
		{"a copy from outside the helpers", "cp $SCENARIO_HELPERS/../standin/main.go main.go\n\nvarve version\n", "where NAME has no directory"},
		{"a copy under a condition", "[unix] cp $SCENARIO_HELPERS/du-total.sh du-total.sh\n\nvarve version\n", "with no [condition] or !"},
		{"a copy under a condition in the block", "cp $SCENARIO_HELPERS/du-total.sh du-total.sh\n[unix] cp $SCENARIO_HELPERS/lab-path.sh lab-path.sh\n\nvarve version\n", "with no [condition] or !"},
		{"a copy negated", "! cp $SCENARIO_HELPERS/du-total.sh du-total.sh\n\nvarve version\n", "with no [condition] or !"},
		{"a copy in braces", "cp ${SCENARIO_HELPERS}/du-total.sh du-total.sh\n\nvarve version\n", "with no [condition] or !"},
		{"a block that runs into a command", "cp $SCENARIO_HELPERS/du-total.sh du-total.sh\nvarve version\n", "end the block of copies with a blank line"},
		{"a copy over a file of the scenario", "cp $SCENARIO_HELPERS/du-total.sh du-total.sh\n\nvarve version\n-- du-total.sh --\necho 0\n", "a file or folder of the scenario too"},
		{"a copy over ./sample", "cp $SCENARIO_HELPERS/du-total.sh sample\n\nvarve version\n-- ./sample --\n", "a file or folder of the scenario too"},
		{"a copy over ./du-total.sh", "cp $SCENARIO_HELPERS/du-total.sh du-total.sh\n\nvarve version\n-- ./du-total.sh --\necho 0\n", "a file or folder of the scenario too"},
		{"a mixed-case helper reference", "varve version\nexec cat $Scenario_Helpers/sample\n", "with no [condition] or !"},
		{"a mixed-case helper reference in a file", "varve version\n-- run.sh --\ncat $Scenario_Helpers/sample\n", "only the block of copies"},
		{"a copy onto a folder of the scenario", "cp $SCENARIO_HELPERS/du-total.sh lab\n\nvarve version\n-- lab/plain.txt --\n", "a file or folder of the scenario too"},
		{"the helpers read by exec", "varve version\nexec cat $SCENARIO_HELPERS/du-total.sh\n", "with no [condition] or !"},
		{"the helpers set by env", "env SCENARIO_HELPERS=$WORK\nvarve version\n", "with no [condition] or !"},
		{"the helpers in a comment", "varve version\n# from $SCENARIO_HELPERS\n", "with no [condition] or !"},
		{"the helpers in a file of the scenario", "varve version\nexec sh run.sh\n-- run.sh --\nsh $SCENARIO_HELPERS/du-total.sh .\n", "only the block of copies"},
	} {
		t.Run(test.rule, func(t *testing.T) {
			refused(t, test.script, test.want)
		})
	}
}

// TestCopiedDestination checks case aliases on platforms with case-insensitive paths.
func TestCopiedDestination(t *testing.T) {
	for _, goos := range []string{"windows", "darwin"} {
		if !copiedDestination([]string{"sample"}, "SAMPLE", goos) {
			t.Errorf("%s: SAMPLE must match copied destination sample", goos)
		}
	}
}

// TestPreflightAccepts shows what the rules of the preflight leave a scenario
// free to write.
func TestPreflightAccepts(t *testing.T) {
	for _, script := range []string{
		// A varve line runs to its end unless its last word may be "&".
		"varve\n",
		"varve show '$ID'\n",
		"varve show ''\n",
		"varve show fs_$ID\n",

		// exec takes variables anywhere but in the program's name.
		"varve version\nexec $WORK/bin/tool $ID --name=$NAME\nexec echo 'varve' '#' # a comment\n",

		// status directly follows the line it checks, where that line runs.
		"varve version\n\n# The exit code.\nstatus 0\nstdout .\n",
		"varve version\n[!windows] ! varve no-such-command\n[!windows] status 2\n",
		"varve version\n[unix] ! varve no-such-command\n[!short] [unix] status 2\n",
		"varve version\nvarve serve &\ninterrupt\n[!windows] status 0\n",

		// One block of copies before any other command, after comments.
		"# A scenario.\n\ncp $SCENARIO_HELPERS/du-total.sh du-total.sh\ncp $SCENARIO_HELPERS/lab-path.sh path.sh\n\nvarve version\n-- lab/plain.txt --\n",
	} {
		accepted(t, script)
	}
}

// TestPreflightKeepsAllocationTool shows that a scenario that uses
// allocated requires the program allocated calls, so that a missing one
// skips the scenario as an exec of it would.
func TestPreflightKeepsAllocationTool(t *testing.T) {
	scenarios, err := checkScenarioFiles(writeScenario(t, "scenario.txtar", "varve version\nallocated lab\n"))
	if err != nil {
		t.Fatal(err)
	}

	var want []string
	if allocationTool != "" {
		want = []string{allocationTool}
	}
	if got := scenarios["scenario"].tools; !slices.Equal(got, want) {
		t.Errorf("the scenario requires %q, not %q", got, want)
	}
}

// TestReadmeExamples shows that each example the README gives of a command
// of the harness is, as it is written, a scenario the preflight accepts.
func TestReadmeExamples(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(readme), "\n## The harness's own commands\n")
	section, _, _ = strings.Cut(section, "\n## ")

	// Every second part is between a pair of fences.
	parts := strings.Split(section, "\n```\n")
	if len(parts) < 11 {
		t.Fatalf("the README has %d examples of the harness's commands; it had 5", len(parts)/2)
	}
	for i := 1; i < len(parts); i += 2 {
		accepted(t, parts[i]+"\n")
	}
}

// TestExitCodeOfVarveLine shows that "varve" passes only at exit code 0 and
// "! varve" only at a code above 0, and neither when varve cannot be
// started.
func TestExitCodeOfVarveLine(t *testing.T) {
	passes(t, "varve exit 0\n! varve exit 1\n")
	fails(t, "varve exit 1\n", "varve failed with exit code 1")
	fails(t, "! varve exit 0\n", "varve succeeded")

	for _, script := range []string{"varve exit 0\n", "! varve exit 1\n"} {
		suite := standInHarness(t, script)
		suite.bin = filepath.Join(t.TempDir(), "no-such-varve.exe")
		mustFail(t, suite, "varve did not run")
	}
}

// TestExitCodeOfVarveThatLeavesAProcess shows that the exit code of a varve
// is its own, and its line waits no longer than the pipe limit, when a
// process it started still holds its output open.
func TestExitCodeOfVarveThatLeavesAProcess(t *testing.T) {
	const held = 20 * time.Second

	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { endHolder(t, listener, held) })

	suite := standInHarness(t, fmt.Sprintf("varve linger %v %v\nstatus 0\n", held, listener.Addr()))
	suite.pipeLimit = 100 * time.Millisecond

	started := time.Now()
	if log, failed := runScenarios(suite); failed {
		t.Fatalf("the scenario fails:\n%s", log)
	}
	if waited := time.Since(started); waited > held/2 {
		t.Fatalf("the varve line waited %v for a process that holds its output for %v", waited, held)
	}
}

// endHolder ends the process that "varve linger" left connected to listener
// and returns once that process is gone, so that it does not outlive the
// test: the process runs until its connection is closed from here, and the
// connection ends from its side only when it has exited. limit is how long
// the process runs when nothing ends it; endHolder waits no longer.
func endHolder(t *testing.T, listener *net.TCPListener, limit time.Duration) {
	defer listener.Close()
	deadline := time.Now().Add(limit)

	if err := listener.SetDeadline(deadline); err != nil {
		t.Error(err)
		return
	}
	conn, err := listener.AcceptTCP()
	if err != nil {
		t.Errorf("no process held the output of varve: %v", err)
		return
	}
	defer conn.Close()

	if err := conn.SetReadDeadline(deadline); err != nil {
		t.Error(err)
		return
	}
	_ = conn.CloseWrite()

	// The read ends when the connection does, however the platform reports
	// that; only the deadline says that the process still runs.
	if _, err := conn.Read(make([]byte, 1)); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the process that held the output of varve still runs %v after its release", limit)
	}
}

// TestStatus shows that status tells one exit code from another.
func TestStatus(t *testing.T) {
	passes(t, `
varve exit 0
status 0
! varve exit 1
status 1
! varve exit 2
status 2
`)
	fails(t, "! varve exit 2\nstatus 1\n", "varve exited with code 2; the scenario expects 1")

	// status leaves the output of the line it checks to the lines after it.
	passes(t, "! varve exit 2\nstatus 2\nstdout '^out$'\nstderr '^err$'\n")

	// A varve that a variable put in the background has no exit code yet.
	fails(t, "varve exit 0\nvarve sleep &$NONE\nstatus 0\n", "there is no exit code to check")
}

// TestEnvironmentOfVarve shows that a varve process gets the variables of
// the allow-list that its scenario sets, and nothing else: no other variable
// of the scenario, and nothing of whoever runs the suite.
func TestEnvironmentOfVarve(t *testing.T) {
	t.Setenv("AWS_SECRET_ACCESS_KEY", "of-whoever-runs-the-suite")
	t.Setenv("VARVE_OUTPUT", "of-whoever-runs-the-suite")
	t.Setenv("NO_COLOR", "of-whoever-runs-the-suite")

	passes(t, `
env VARVE_PATH_MAP=/work=mac:/Users/me VARVE_OUTPUT=json NO_COLOR=1 TZ=UTC
env AWS_ENDPOINT_URL=http://127.0.0.1:1 AWS_ACCESS_KEY_ID=replay
env STORAGE_EMULATOR_HOST=127.0.0.1:2 GOOGLE_APPLICATION_CREDENTIALS=$WORK/gcs.json
env AZURE_STORAGE_CONNECTION_STRING=replay
env EDITOR=vi
varve env
stdout '^VARVE_PATH_MAP=/work=mac:/Users/me$'
stdout '^VARVE_OUTPUT=json$'
stdout '^NO_COLOR=1$'
stdout '^TZ=UTC$'
stdout '^AWS_ENDPOINT_URL=http://127\.0\.0\.1:1$'
stdout '^AWS_ACCESS_KEY_ID=replay$'
stdout '^STORAGE_EMULATOR_HOST=127\.0\.0\.1:2$'
stdout '^GOOGLE_APPLICATION_CREDENTIALS=.*gcs\.json$'
stdout '^AZURE_STORAGE_CONNECTION_STRING=replay$'
stdout '^VARVE_HOME=.*\.varve-home$'
! stdout EDITOR
! stdout '^PATH='
! stdout '^WORK='
! stdout of-whoever-runs-the-suite
`)

	passes(t, `
varve env
! stdout 'VARVE_OUTPUT|AWS_|NO_COLOR'
! stdout of-whoever-runs-the-suite
`)
}

// TestSharedHelpers shows that a scenario's copy of a shared helper lands in
// its work directory, and that varve does not get SCENARIO_HELPERS.
func TestSharedHelpers(t *testing.T) {
	passes(t, `
cp $SCENARIO_HELPERS/du-total.sh du-total.sh

varve env
! stdout HELPERS
grep '^# Prints the bytes on disk' $WORK/du-total.sh
`)
}

// TestStandardInputOfVarve shows that stdin feeds the next varve line, and
// only that one.
func TestStandardInputOfVarve(t *testing.T) {
	passes(t, `
stdin paths.txt
varve cat
cmp stdout paths.txt

varve cat
! stdout .

varve echo from the last command
stdin stdout
varve cat
stdout '^from the last command$'

-- paths.txt --
/data/a b
/data/ünïcode
`)
}

// TestTee shows that the reader of a tee line has what the next varve line
// prints while that varve still runs, and that the output stays for stdout.
func TestTee(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address := listener.Addr().String()

	// The stand-in exits with code 0 only when its connection is closed,
	// and it is closed here only once the word it printed has been read.
	read := make(chan error, 1)
	go func() {
		read <- closeAfterReading(listener, "said\n")
	}()

	passes(t, fmt.Sprintf("tee %[1]s\nvarve say said 10s %[1]s\nstdout '^said$'\n", address))
	if err := <-read; err != nil {
		t.Fatal(err)
	}

	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	fails(t, fmt.Sprintf("varve exit 0\ntee %s\nvarve exit 0\n", address), "tee: nothing reads at "+address)
	fails(t, fmt.Sprintf("varve exit 0\ntee %s\nvarve sleep &\n", address), "tee is for a varve line that runs to its end")
}

// TestTeeEndsAtTheDeadline shows that a reader that stops taking the output
// of a tee line does not keep the line from ending at the harness's
// deadline. The stand-in leaves a process that prints more than the
// connection holds, which the deadline does not kill, so the tee still has
// output to send when the deadline comes.
func TestTeeEndsAtTheDeadline(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	// The reader takes one byte, which shows that the output has begun to
	// arrive, and nothing after it.
	type accepted struct {
		reader net.Conn
		err    error
	}
	began := make(chan accepted, 1)
	go func() {
		reader, err := listener.Accept()
		if err == nil {
			_, err = io.ReadFull(reader, make([]byte, 1))
		}
		began <- accepted{reader, err}
	}()

	suite := standInHarness(t, fmt.Sprintf("tee %s\nvarve flood\n", listener.Addr()))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	suite.ctx = ctx

	type result struct {
		log    string
		failed bool
	}
	ended := make(chan result, 1)
	go func() {
		log, failed := runScenarios(suite)
		ended <- result{log, failed}
	}()

	first := <-began
	if first.err != nil {
		t.Fatalf("the reader of the tee has none of the output: %v", first.err)
	}
	defer first.reader.Close()

	cancel()
	select {
	case ran := <-ended:
		if !ran.failed || !strings.Contains(ran.log, "at the suite's deadline") {
			t.Fatalf("the scenario does not fail at the deadline:\n%s", ran.log)
		}
	case <-time.After(10 * time.Second):
		_ = first.reader.Close()
		<-ended
		t.Fatal("the tee line still ran 10s after the deadline, until its reader closed")
	}
}

// closeAfterReading accepts the connection of a tee and reads want from
// it, then accepts the next connection, which is the stand-in's, and closes
// it. It fails if the tee sends anything else first.
func closeAfterReading(listener net.Listener, want string) error {
	reader, err := listener.Accept()
	if err != nil {
		return err
	}
	defer reader.Close()

	got := make([]byte, len(want))
	if _, err := io.ReadFull(reader, got); err != nil {
		return fmt.Errorf("the reader of the tee has %q of %q: %v", got, want, err)
	}
	if string(got) != want {
		return fmt.Errorf("the reader of the tee has %q, not %q", got, want)
	}

	held, err := listener.Accept()
	if err != nil {
		return err
	}

	return held.Close()
}

// TestCapture shows each form of capture, and that the variable reaches a
// later line.
func TestCapture(t *testing.T) {
	passes(t, `
varve echo fs_3kq9
capture ID stdout
varve echo show $ID
stdout '^show fs_3kq9$'

varve echo registered fs_77aa at /data
capture WHOLE stdout 'fs_[0-9a-z]+'
capture GROUP stdout 'at (.+)$'
! varve exit 3
capture ERR stderr
varve echo $WHOLE $GROUP $ERR
stdout '^fs_77aa /data err$'

capture TOKEN token.txt
capture VARVE_OUTPUT token.txt
varve env
stdout '^VARVE_OUTPUT=s3cr3t$'
! stdout TOKEN

-- token.txt --
s3cr3t
`)
	fails(t, "varve echo one\ncapture ID stdout two\n", `no match for "two" in stdout`)
	fails(t, "varve env\ncapture ID stdout\n", "stdout is more than one line")
	fails(t, "varve cat\ncapture ID stdout\n", "nothing to capture in stdout")
}

// TestEmpty shows that empty passes on no bytes only: a line break is not
// nothing.
func TestEmpty(t *testing.T) {
	passes(t, "varve cat\nempty stdout\nempty stderr\n")
	fails(t, "varve echo\nempty stdout\n", `stdout is not empty: "\n"`)
	fails(t, "! varve exit 1\nempty stderr\n", `stderr is not empty: "err\n"`)
}

// TestCmpvars shows that cmpvars fills only the expected file, compares
// the whole of the output, and refuses a placeholder that no name fills.
func TestCmpvars(t *testing.T) {
	passes(t, `
varve echo fs_3kq9 at 0s ago
capture ID stdout '^(fs_[0-9a-z]+)'
capture AGE stdout '([0-9]+s ago)$'
cmpvars stdout want.txt ID AGE

-- want.txt --
@ID@ at @AGE@
`)
	fails(t, "varve echo fs_3kq9 at 0s ago\ncapture ID stdout '^(fs_[0-9a-z]+)'\ncmpvars stdout want.txt ID\n-- want.txt --\n@ID@ at 1s ago\n", "stdout and want.txt differ")
	fails(t, "varve echo a b\ncapture ID stdout '^(a)'\ncmpvars stdout want.txt ID\n-- want.txt --\n@ID@\n", "stdout and want.txt differ")
	// A value that looks like a placeholder is text, whatever the order of the names.
	passes(t, "varve echo @B@ wrong\nenv A=@B@ B=wrong\ncmpvars stdout want.txt A B\n-- want.txt --\n@A@ @B@\n")
	fails(t, "varve echo wrong wrong\nenv A=@B@ B=wrong\ncmpvars stdout want.txt A B\n-- want.txt --\n@A@ @B@\n", "stdout and want.txt differ")
	// want is a file: stdout names no file here, though the output would match itself.
	fails(t, "env ID=@ID@\nvarve echo @ID@\ncmpvars stdout stdout ID\n", "cannot read stdout")
	// Each name must be filled, not only appear: @A@ takes the first @ of @B@.
	fails(t, "varve echo xB@\nenv A=x B=y\ncmpvars stdout want.txt A B\n-- want.txt --\n@A@B@\n", "want.txt has no @B@")
	fails(t, "varve echo a\ncmpvars stdout want.txt ID\n-- want.txt --\n@ID@\n", "ID is not set")
	fails(t, "varve echo a\ncapture ID stdout\ncmpvars stdout want.txt ID\n-- want.txt --\na\n", "want.txt has no @ID@")
	fails(t, "varve echo a\ncapture ID stdout\ncmpvars stdout want.txt ID\n-- want.txt --\n@ID@ @AGE@\n", "want.txt has @AGE@, which no NAME of the line fills")
}

// TestBackgroundVarve shows a varve that runs while other lines do, the two
// ways to wait for it, and that interrupt checks its exit and its output.
func TestBackgroundVarve(t *testing.T) {
	passes(t, `
freeport PORT
varve serve 127.0.0.1:$PORT ready 0 &
waitfor tcp 127.0.0.1:$PORT
waitfor file ready
varve echo meanwhile
stdout meanwhile
interrupt
status 0
stdout '^serving$'
stderr '^interrupted$'

varve serve - again 3 &
waitfor file again
! interrupt
status 3
`)

	// A varve that ends as soon as it has made what the scenario waits for
	// is not one that interrupt can check.
	passes(t, "varve exit 0\nvarve touch made &\nwaitfor file made\n")
	fails(t, "varve exit 0\nvarve touch made &\nwaitfor file made\nvarve pause 1s\ninterrupt\n", "varve had ended before the interrupt (exit status 0)")

	fails(t, "varve exit 0\nvarve serve - ready 3 &\nwaitfor file ready\ninterrupt\n", "varve failed with exit code 3")
	fails(t, "varve exit 0\nvarve serve - ready 0 &\nwaitfor file ready\n! interrupt\n", "varve succeeded")
	if runtime.GOOS != "windows" {
		fails(t, "varve exit 0\nvarve sleep &\ninterrupt\n", "varve did not exit by itself")
	}
}

// TestBackgroundVarveMisused shows what fails a scenario that asks for a
// second varve in the background, or interrupts one that is not there.
func TestBackgroundVarveMisused(t *testing.T) {
	fails(t, "varve exit 0\nvarve sleep &\nvarve sleep &\n", "a varve is already running in the background")
	fails(t, "varve exit 0\nvarve serve - ready 0 &\nwaitfor file ready\ninterrupt\ninterrupt\n", "no varve is running in the background")
}

// TestWaitforGivesUp shows that waitfor fails at its time limit, and without
// waiting for the limit when the varve it waits for has ended.
func TestWaitforGivesUp(t *testing.T) {
	for _, test := range []struct {
		script string
		want   string
	}{
		{"varve exit 0\nwaitfor file never\n", "file never was not there after 200ms"},
		{"varve exit 0\nfreeport PORT\nwaitfor tcp 127.0.0.1:$PORT\n", "was not there after 200ms"},
		{"varve exit 0\nvarve sleep &\nwaitfor file never\n", "file never was not there after 200ms"},
	} {
		suite := standInHarness(t, test.script)
		suite.waitLimit = 200 * time.Millisecond
		mustFail(t, suite, test.want)
	}

	fails(t, "varve exit 0\nvarve exit 7 &\nwaitfor file never\n", "the varve in the background ended (exit status 7)")
}

// TestInterruptGivesUp shows that a varve that ignores the interrupt is
// killed at the time limit, and fails its scenario.
func TestInterruptGivesUp(t *testing.T) {
	suite := standInHarness(t, `
varve exit 0
varve ignore ignoring &
waitfor file ignoring
interrupt
`)
	suite.waitLimit = 200 * time.Millisecond
	mustFail(t, suite, "varve was still running 200ms after the interrupt and was killed")
}

// TestBackgroundVarveDoesNotOutliveItsScenario shows that a varve left
// running is ended with its scenario, whether the scenario passes or fails.
func TestBackgroundVarveDoesNotOutliveItsScenario(t *testing.T) {
	for _, last := range []string{"varve exit 0", "! varve exit 0"} {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}

		script := fmt.Sprintf("varve exit 0\nvarve serve %[1]s - 0 &\nwaitfor tcp %[1]s\n%[2]s\n", address, last)
		log, failed := runScenarios(standInHarness(t, script))
		if failed != strings.HasPrefix(last, "!") || strings.Contains(log, "was not there") {
			t.Fatalf("the scenario did not run to its last line:\n%s", log)
		}

		if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
			_ = conn.Close()
			t.Fatalf("after a scenario that ends in %q, its varve still listens on %s", last, address)
		}
	}
}

// TestDeadlineEndsEveryLine shows that no line hangs the suite: at the
// harness's deadline a varve line and a waitfor line fail, whether or not
// the line expects a failure.
func TestDeadlineEndsEveryLine(t *testing.T) {
	for _, test := range []struct {
		script string
		want   string
	}{
		{"! varve sleep\n", "varve was still running at the suite's deadline"},
		{"varve sleep &\nwaitfor file never\nvarve exit 0\n", "was not there at the suite's deadline"},
	} {
		suite := standInHarness(t, test.script)

		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		suite.ctx = ctx
		mustFail(t, suite, test.want)
		cancel()
	}
}

// TestDeadlineEndsVarveInTheBackground shows that the harness's deadline
// ends a varve in the background while its scenario still runs: a command
// of this test waits for that end, so the scenario reaches its next line
// only if the varve ended before anything else killed it.
func TestDeadlineEndsVarveInTheBackground(t *testing.T) {
	suite := standInHarness(t, "varve sleep &\nended\nvarve exit 0\n")

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	suite.ctx = ctx

	params := suite.params()
	params.Cmds["ended"] = func(ts *testscript.TestScript, _ bool, _ []string) {
		select {
		case <-current(ts).background.done:
		case <-time.After(10 * time.Second):
			ts.Fatalf("the varve in the background outlived the deadline")
		}
	}

	var ran outcome
	testscript.RunT(&ran, params)
	if log := ran.log.String(); !strings.Contains(log, "> varve exit 0") {
		t.Fatalf("the scenario did not get past its varve in the background:\n%s", log)
	}
}

// TestExitCodeRefusesTheKillAtTheDeadline shows that an exit code is not
// taken for varve's own once the harness has killed varve. On Windows a
// killed process has exit code 1, so the test gives exitCode that very
// result, on every system: a process that exited with 1, and a context that
// is done.
func TestExitCodeRefusesTheKillAtTheDeadline(t *testing.T) {
	bin, err := standIn()
	if err != nil {
		t.Fatal(err)
	}
	exitedWithOne := exec.Command(bin, "exit", "1").Run()

	code, err := exitCode(context.Background(), exitedWithOne)
	if code != 1 || err != nil {
		t.Fatalf("exit code 1 of a varve that was not killed: got %d, %v", code, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code, err := exitCode(ctx, exitedWithOne); err == nil {
		t.Fatalf("exit code %d is taken for varve's own after the harness's deadline", code)
	}
}
