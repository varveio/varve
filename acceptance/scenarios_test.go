// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package acceptance runs the scenarios in scenarios/ against a built varve
// binary. It imports nothing from Varve: the binary that VARVE_BIN names is
// the only thing under test, and it is run as a user would run it.
package acceptance

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
)

const (
	// scenarioDir holds one testscript file per scenario and nothing else.
	scenarioDir = "scenarios"

	// helpersDir holds the helper files that scenarios share. A scenario
	// copies the ones it uses into its work directory from $SCENARIO_HELPERS,
	// which names this directory.
	helpersDir = "testdata/scenario-helpers"

	// pythonDir holds sitecustomize.py, which every python3 of a scenario
	// loads: it keeps a stand-in server from looking up the host's name.
	pythonDir = "testdata/python"

	// killBeforeDeadline is how long before the test deadline a varve process
	// that is still running is killed, which leaves time to report its
	// scenario.
	killBeforeDeadline = 5 * time.Second

	// waitLimit is how long waitfor waits for what it is told to wait for,
	// and how long interrupt waits for varve to exit.
	waitLimit = 30 * time.Second

	// pipeLimit is how long after a varve process has ended the harness
	// still reads its output, which a process varve started may hold open.
	pipeLimit = 2 * time.Second

	// relayArgument, as the only argument of this test binary, makes it copy
	// its standard input to its standard output instead of running tests.
	relayArgument = "relay-standard-input"

	jqPathVariable   = "ACCEPTANCE_JQ_PATH"
	quietDirVariable = "VARVE_ACCEPTANCE_QUIET_DIR"
)

var (
	// isolationEnv names the variables every varve process gets, with the
	// values isolate and testscript give them or the scenario's own.
	isolationEnv = []string{
		"HOME",
		"USERPROFILE",
		"VARVE_HOME",
		"TMPDIR",
		"TMP",
	}

	// scenarioEnvNames and scenarioEnvPrefixes are the allow-list of the
	// other variables a varve process gets, and only from a scenario that
	// sets them itself: Varve's own, the two that shape its output, and the
	// ones the AWS, Google and Azure SDKs read for an endpoint or a
	// credential. PATH is not among them, and nothing set by whoever runs
	// the suite is.
	scenarioEnvNames = []string{
		"NO_COLOR",
		"TZ",
		"STORAGE_EMULATOR_HOST",
		"GCE_METADATA_HOST",
	}
	scenarioEnvPrefixes = []string{
		"VARVE_",
		"AWS_",
		"GOOGLE_",
		"AZURE_",
	}
)

// wholeMountScenarios names the exclusive scenarios and any folder they deny.
var wholeMountScenarios = map[string]string{
	"du-filesystem":                            "",
	"du-filesystem-file":                       "",
	"du-filesystem-formats":                    "",
	"du-filesystem-live":                       "",
	"folder-refresh-add":                       "",
	"folder-refresh-delete":                    "",
	"folder-refresh-empty":                     "",
	"folder-refresh-file-to-folder":            "",
	"folder-refresh-folder-to-file":            "",
	"folder-refresh-gone":                      "",
	"folder-refresh-nested":                    "",
	"folder-refresh-new-folder":                "",
	"folder-refresh-new-intermediate":          "",
	"folder-refresh-newest":                    "",
	"folder-refresh-older-inventory":           "",
	"folder-refresh-rename":                    "",
	"folder-refresh-siblings":                  "",
	"folder-refresh-twice":                     "",
	"inventory-commands":                       "",
	"inventory-commands-ended":                 "",
	"inventory-commands-kept":                  "lab/locked",
	"inventory-lifecycle":                      "",
	"inventory-lifecycle-future":               "",
	"inventory-lifecycle-import":               "",
	"inventory-lifecycle-left-out":             "lab/locked",
	"inventory-lifecycle-registered-later":     "",
	"inventory-lifecycle-replaced":             "",
	"inventory-removal":                        "",
	"inventory-removal-refused":                "",
	"inventory-rename":                         "",
	"inventory-status":                         "",
	"inventory-status-record-removed":          "",
	"inventory-unread-per-folder":              "lab/sub/locked",
	"machine-sends-listing":                    "",
	"refresh-unregistered-unread":              "lab/sub/locked",
	"refresh-unregistered-unread-again":        "lab/sub/locked",
	"refresh-unregistered-unread-paths":        "lab/sub/locked",
	"refresh-unregistered-unread-require-full": "lab/sub/locked",
	"refresh-unregistered-varve-home":          "",
	"register-refresh-after-inventory":         "",
	"summary":                                  "",
	"summary-filesystem":                       "",
	"summary-no-inventory":                     "",
}

// TestMain runs the tests or dispatches a helper started by the harness.
func TestMain(m *testing.M) {
	runBackgroundInterruptHelper()

	if len(os.Args) == 2 && os.Args[1] == relayArgument {
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	commands := make(map[string]func())
	if runtime.GOOS == "windows" {
		// In the child jq shim, Main dispatches runJQ by executable name.
		// In the suite, register the shim only when real jq is available.
		if filepath.Base(os.Args[0]) == "jq.exe" {
			commands["jq"] = runJQ
		} else {
			runWithPrivateConsole()
			// Look past batch wrappers earlier on PATH. cmd.exe can
			// reinterpret the quoting in inline jq filters.
			path, err := exec.LookPath("jq.exe")
			if errors.Is(err, exec.ErrNotFound) {
				path, err = exec.LookPath("jq")
			}
			if err == nil {
				jqPath = path
				commands["jq"] = runJQ
			}
		}
	}
	testscript.Main(cleanupTests{m}, commands)
}

var jqPath string

// suiteMountLock protects harness tests and suite setup and cleanup. Scenario
// subtests acquire their own locks while the suite lock is released.
var suiteMountLock *os.File

type cleanupTests struct {
	*testing.M
}

var quietDir string

// checkQuietDir tests write access under the same lock as the scenarios.
func checkQuietDir(dir string) error {
	lock, err := lockMount(dir, true, true)
	if err != nil {
		return err
	}

	probe, err := os.MkdirTemp(dir, "varve-quiet-check-")
	if err == nil {
		err = os.Remove(probe)
	}
	return errors.Join(err, lock.Close())
}

// Run holds a shared lock for harness tests and stand-in cleanup.
func (m cleanupTests) Run() int {
	if dir, set := os.LookupEnv(quietDirVariable); set {
		absolute, err := filepath.Abs(dir)
		switch {
		case dir == "":
			err = errors.New("directory path is empty")
		case err == nil:
			err = checkQuietDir(absolute)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s=%q: %v\n", quietDirVariable, dir, err)
			return 1
		}
		quietDir = absolute
	}

	lock, err := lockMount(os.TempDir(), false, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	suiteMountLock = lock

	code := m.M.Run()
	if suiteMountLock != nil {
		if standInDir != "" {
			_ = os.RemoveAll(standInDir)
		}
		if err := suiteMountLock.Close(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}

	return code
}

// TestScenarios runs each file in scenarioDir as the subtest
// TestScenarios/<name>, where <name> is the file's name without ".txtar".
func TestScenarios(t *testing.T) {
	// The subtests run in parallel after this function returns, so the
	// context is canceled by Cleanup, which waits for them.
	ctx := context.Background()
	if deadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-killBeforeDeadline))
		t.Cleanup(cancel)
	}

	// Keep scenario work on TMPDIR even when GOTMPDIR is on another mount.
	temp := os.TempDir()
	t.Setenv("GOTMPDIR", temp)

	// Parallel children start after this function returns. Once their
	// cleanup has finished, harness tests can resume under a shared lock.
	defer func() {
		closeMount(t, suiteMountLock)
		suiteMountLock = nil
	}()
	t.Cleanup(func() {
		suiteMountLock = holdMount(t, temp, false)
	})

	scratch, err := os.MkdirTemp(temp, "varve-binary-check-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(scratch)

	bin, err := binaryUnderTest(ctx, scratch)
	if err != nil {
		t.Fatal(err)
	}
	suite, err := newHarness(ctx, bin, scenarioDir)
	if err != nil {
		t.Fatal(err)
	}

	params := suite.params()
	params.WorkdirRoot = scenarioWorkdirRoot(t)
	params.Setup = suite.setupOnSharedMount
	params.Deadline, _ = t.Deadline()
	suite.runScenarios(t, temp, params)
}

// scenarioWorkdirRoot leaves room for Windows Unix socket paths, whose
// length includes the temporary directory testscript gives each scenario.
func scenarioWorkdirRoot(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return ""
	}

	root, err := os.MkdirTemp("", "v")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	return root
}

func (h *harness) runScenarios(t *testing.T, temp string, params testscript.Params) {
	if quietDir == "" {
		testscript.RunT(mountTests{T: t, temp: temp, workdirRoot: params.WorkdirRoot}, params)
		return
	}

	quiet := params
	quiet.Dir = ""
	quiet.WorkdirRoot = quietDir
	quiet.Condition = scenarioCondition(quietDir)
	params.Dir = ""
	for _, name := range slices.Sorted(maps.Keys(h.scenarios)) {
		file := filepath.Join(h.dir, name+".txtar")
		if _, exclusive := wholeMountScenarios[name]; exclusive {
			quiet.Files = append(quiet.Files, file)
		} else {
			params.Files = append(params.Files, file)
		}
	}
	testscript.RunT(mountTests{T: t, temp: temp, workdirRoot: params.WorkdirRoot}, params)
	testscript.RunT(mountTests{T: t, temp: quietDir, workdirRoot: quiet.WorkdirRoot}, quiet)
}

type mountTests struct {
	*testing.T
	temp        string
	workdirRoot string
}

func (t mountTests) Run(name string, run func(testscript.T)) {
	t.T.Run(name, func(sub *testing.T) {
		sub.Parallel()

		_, exclusive := wholeMountScenarios[name]
		lock := holdMount(sub, t.temp, exclusive)
		sub.Cleanup(func() { closeMount(sub, lock) })
		if t.workdirRoot != "" {
			// WorkdirRoot makes testscript leave its script directory to us.
			// Reserve it before extraction and release it after fixture restore.
			work := filepath.Join(t.workdirRoot, "script-"+name)
			if err := os.Mkdir(work, 0o700); err != nil {
				sub.Fatal(err)
			}
			sub.Cleanup(func() {
				if err := os.RemoveAll(work); err != nil {
					sub.Error(err)
				}
			})
		}
		run(mountTests{T: sub})
	})
}

// Run schedules the subtest and takes the lock before testscript creates
// or unpacks the work directory. Cleanup releases it after testscript returns.
func (t mountTests) Parallel() {}

func (t mountTests) Verbose() bool { return testing.Verbose() }

func holdMount(t *testing.T, temp string, exclusive bool) *os.File {
	t.Helper()

	lock, err := lockMount(temp, exclusive, false)
	if err != nil {
		t.Fatal(err)
	}

	return lock
}

func closeMount(t *testing.T, lock *os.File) {
	t.Helper()

	if err := lock.Close(); err != nil {
		t.Error(err)
	}
}

const mountLockDirectory = "varve-acceptance-locks"

// harness runs the scenarios of one directory against one binary.
type harness struct {
	ctx       context.Context     // done when a varve still running is to be killed
	bin       string              // the binary under test
	relay     string              // this test binary, which standardInput starts
	dir       string              // the scenarios' directory
	scenarios map[string]scenario // what the preflight kept of each, by name
	waitLimit time.Duration       // see the constant waitLimit
	pipeLimit time.Duration       // see the constant pipeLimit
}

// newHarness returns the harness that runs the scenarios in dir against bin,
// or the first reason the preflight refuses one of them.
func newHarness(ctx context.Context, bin, dir string) (*harness, error) {
	scenarios, err := checkScenarioFiles(dir)
	if err != nil {
		return nil, err
	}
	relay, err := os.Executable()
	if err != nil {
		return nil, err
	}

	return &harness{
		ctx:       ctx,
		bin:       bin,
		relay:     relay,
		dir:       dir,
		scenarios: scenarios,
		waitLimit: waitLimit,
		pipeLimit: pipeLimit,
	}, nil
}

// scenarioCondition answers the harness's own conditions for scenarios
// whose work directories are made in root, or in the temporary folder
// where root is "".
func scenarioCondition(root string) func(cond string) (bool, error) {
	fixtures := fixtureConditions(root)

	return func(cond string) (bool, error) {
		if cond == otherVolumeCondition {
			// On Windows, setup has already provided the fixture or skipped.
			return runtime.GOOS == "windows", nil
		}
		if handled, ok, err := fixtures(cond); handled {
			return ok, err
		}
		return false, fmt.Errorf("unknown condition %q", cond)
	}
}

// params returns what testscript needs to run the harness's scenarios: the
// isolation of each, and the script commands the harness adds.
func (h *harness) params() testscript.Params {
	return testscript.Params{
		Dir:                 h.dir,
		Setup:               h.setup,
		RequireExplicitExec: true,
		Condition:           scenarioCondition(""),
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"absent":    absent,
			"allocated": allocatedSize,
			"allow":     allow,
			"capture":   capture,
			"cmpvars":   cmpvars,
			"deny":      deny,
			"empty":     empty,
			"fill":      fill,
			"freeport":  freeport,
			"hardlink":  hardlink,
			"hold":      hold,
			"interrupt": h.interrupt,
			"status":    status,
			"sync":      syncDisks,
			"tee":       tee,
			"varve":     h.varve,
			"waitfor":   h.waitfor,
		},
	}
}

// setupOtherVolume gives a Windows scenario scratch outside its work volume.
func setupOtherVolume(env *testscript.Env) error {
	checkout, err := os.Getwd()
	if err != nil {
		return err
	}
	cache, _ := os.UserCacheDir()
	volume := filepath.VolumeName(env.WorkDir)
	for _, parent := range []string{os.TempDir(), checkout, cache} {
		if !filepath.IsAbs(parent) || strings.EqualFold(filepath.VolumeName(parent), volume) {
			continue
		}

		dir, err := os.MkdirTemp(parent, ".varve-other-volume-")
		if err != nil {
			return err
		}
		env.Defer(func() {
			restoreErr := os.Chmod(dir, 0o700)
			removeErr := os.RemoveAll(dir)
			if err := errors.Join(restoreErr, removeErr); err != nil {
				env.T().Fatal(err)
			}
		})
		env.Setenv("OTHER_VOLUME_DIR", dir)
		return nil
	}

	return nil
}

// setup checks prerequisites for this scenario before its tool guards can
// skip it. An explicit allowance applies only to the named missing tool.
func (h *harness) setup(env *testscript.Env) error {
	name := strings.TrimPrefix(filepath.Base(env.WorkDir), "script-")
	scenario := h.scenarios[name]
	allowed := strings.Split(os.Getenv("VARVE_ACCEPTANCE_ALLOW_MISSING"), ",")
	var missing string
	for _, tool := range scenario.tools {
		if _, err := exec.LookPath(tool); err == nil {
			continue
		}
		if !slices.Contains(allowed, tool) {
			return fmt.Errorf("required tool %q is missing from PATH", tool)
		}
		missing = tool
	}
	if missing != "" {
		env.T().Skip(fmt.Sprintf("required tool %q is missing from PATH (explicitly allowed)", missing))
	}

	if runtime.GOOS == "darwin" {
		// macOS caps a Unix socket path at 104 bytes, and varve serve puts its
		// socket under TMPDIR, which testscript sets to $WORK/.tmp: under
		// /var/folders that is too long. A short folder under /tmp keeps it
		// within the limit, one per scenario.
		tmp, err := os.MkdirTemp("/tmp", "v")
		if err != nil {
			return err
		}
		env.Defer(func() {
			if err := os.RemoveAll(tmp); err != nil {
				env.T().Fatal(err)
			}
		})
		env.Setenv("TMPDIR", tmp)
	}
	if runtime.GOOS == "windows" {
		// Keep long scenario names out of the socket path while preserving
		// a separate temporary directory for each scenario.
		tmp, err := os.MkdirTemp(filepath.Dir(env.WorkDir), "t")
		if err != nil {
			return err
		}
		env.Defer(func() {
			if err := os.RemoveAll(tmp); err != nil {
				env.T().Fatal(err)
			}
		})
		env.Setenv("TMP", tmp)
		env.Setenv("TMPDIR", tmp)
		env.Setenv("SERVE_SOCKET", "npipe:///varve-acceptance-"+rand.Text())

		if scenario.otherVolume {
			if err := setupOtherVolume(env); err != nil {
				return err
			}
			if env.Getenv("OTHER_VOLUME_DIR") == "" {
				env.T().Skip("scenario needs a Windows scratch directory on a different volume from its work directory")
			}
		}
	}
	return isolate(env)
}

// setupOnSharedMount registers fixture restoration while the lock is held.
func (h *harness) setupOnSharedMount(env *testscript.Env) error {
	t := env.T().(mountTests)
	if folder := wholeMountScenarios[filepath.Base(t.Name())]; folder != "" {
		t.Cleanup(func() {
			// Restore access even if an assertion failed before the script could.
			path := filepath.Join(env.WorkDir, folder)
			if err := os.Chmod(path, 0o755); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		})
	}

	return h.setup(env)
}

// binaryUnderTest returns the absolute path of the binary VARVE_BIN names,
// after starting it once in the empty directory scratch to show that it can
// be started. It never looks on PATH: a suite that ran whatever varve
// happened to be installed would report on the wrong program.
func binaryUnderTest(ctx context.Context, scratch string) (string, error) {
	value := os.Getenv("VARVE_BIN")
	if value == "" {
		return "", errors.New("VARVE_BIN is not set: set it to the path of the varve binary to test")
	}

	path, err := filepath.Abs(value)
	if err != nil {
		return "", fmt.Errorf("VARVE_BIN=%q cannot be started: %v", value, err)
	}
	if err := checkRunsAsNamed(path); err != nil {
		return "", fmt.Errorf("VARVE_BIN=%q cannot be started: %v", value, err)
	}

	// Only the operating system can say whether a file is a program, so the
	// check is to start it. The process is killed without waiting for what
	// it would do: no exit status of varve is a reason to run no scenario.
	cmd := varveProcess(ctx, path, scratch, []string{
		"HOME=" + scratch,
		"USERPROFILE=" + scratch,
		"VARVE_HOME=" + filepath.Join(scratch, ".varve-home"),
		"TMPDIR=" + scratch,
		"TMP=" + scratch,
	})
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("VARVE_BIN=%q cannot be started: %v", value, err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()

	return path, nil
}

// checkRunsAsNamed fails when os/exec would start a file other than path. On
// Windows it appends an extension from PATHEXT, and so can start a neighbor
// such as varve.exe, unless path has an extension and names a file. Other
// systems start exactly the path they are given.
func checkRunsAsNamed(path string) error {
	if runtime.GOOS != "windows" {
		return nil
	}

	if filepath.Ext(path) == "" {
		return errors.New("on Windows the path must end in the file's extension, as in varve.exe")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return errors.New("it is a directory")
	}

	return nil
}

// varveProcess returns the command that runs bin in dir with args. Its whole
// environment is env and PWD, so nothing set by whoever runs the suite reaches
// the process, apart from SYSTEMROOT, which os/exec adds on Windows. The
// process is killed when ctx is done.
func varveProcess(ctx context.Context, bin, dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	// A nil Env would mean the caller's environment.
	cmd.Env = append([]string{"PWD=" + dir}, env...)

	return cmd
}

// isolate gives a scenario a home directory and a record of its own, both
// under its work directory, so that no scenario reads or writes the record or
// the credentials of whoever runs the suite. The home directory exists and is
// empty. VARVE_HOME is named and not created, so a scenario can assert that a
// command left it absent. SCENARIO_HELPERS names helpersDir, which the
// preflight lets a scenario only copy from. PYTHONPATH names pythonDir.
func isolate(env *testscript.Env) error {
	helpers, err := filepath.Abs(helpersDir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(helpers); err != nil {
		return err
	}

	python, err := filepath.Abs(pythonDir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(python, "sitecustomize.py")); err != nil {
		return err
	}

	home := filepath.Join(env.WorkDir, ".home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}

	// os.UserHomeDir reads USERPROFILE on Windows and HOME elsewhere.
	env.Setenv("HOME", home)
	env.Setenv("USERPROFILE", home)
	env.Setenv("VARVE_HOME", filepath.Join(env.WorkDir, ".varve-home"))
	env.Setenv(helpersVariable, helpers)
	env.Setenv("PYTHONPATH", python)
	if jqPath != "" {
		env.Setenv(jqPathVariable, jqPath)
	}
	env.Values[runKey{}] = &run{t: env.T()}

	return nil
}

// reachesVarve reports whether a variable with this name, which isolationEnv
// does not name, is passed to the varve processes of a scenario that sets it.
func reachesVarve(name string) bool {
	if slices.Contains(scenarioEnvNames, name) {
		return true
	}

	return slices.ContainsFunc(scenarioEnvPrefixes, func(prefix string) bool {
		return strings.HasPrefix(name, prefix)
	})
}

// environment returns the variables a varve process of the scenario gets:
// those isolationEnv names, and those the scenario sets itself that
// reachesVarve admits, each with the value it has in the scenario now. A
// variable that is unset or empty is not passed.
func (h *harness) environment(ts *testscript.TestScript) []string {
	var env []string
	for _, name := range slices.Concat(isolationEnv, h.scenarios[ts.Name()].env) {
		if value := ts.Getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}

	return env
}
