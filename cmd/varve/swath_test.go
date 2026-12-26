// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/testtemp"
)

// runAsVarve makes this test binary the varve executable when it is started
// with it set: the built-in swath needs the real process.
const runAsVarve = "VARVE_TEST_RUN_AS_VARVE"

// stuckVarveLimit bounds a varve this test binary plays: a command still
// running then prints every goroutine's stack and fails, so a hang names
// where it waits instead of running into the package's deadline. A
// listing child, whose stderr is its attempt's log, prints its stacks
// first.
const stuckVarveLimit = 3 * time.Minute

// everyFolderIsAMount locates directory as the top of its own mount, so
// temporary test folders can be added as Filesystems without listing the disk
// that holds them.
func everyFolderIsAMount(_ context.Context, directory string) (mounts.Location, error) {
	return mounts.Location{Point: directory}, nil
}

func testServiceOptions() service.Options {
	return service.Options{MountLocator: everyFolderIsAMount}
}

func TestMain(m *testing.M) {
	if os.Getenv(runAsVarve) == "1" {
		limit := stuckVarveLimit
		if swathlist.IsChild(os.Args[1:]) {
			limit -= 30 * time.Second
		}
		time.AfterFunc(limit, func() {
			fmt.Fprintf(os.Stderr, "varve still running after %s:\n", limit)
			_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 2)
			os.Exit(2)
		})
		os.Exit(runMain(os.Args[1:], testServiceOptions()))
	}

	testtemp.Resolve()

	os.Exit(m.Run())
}

// varveProcess returns this test binary started as varve with args, over
// the varve home at home and with extra environment.
func varveProcess(t *testing.T, home string, args []string, extra ...string) *exec.Cmd {
	t.Helper()

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	process := exec.Command(executable, args...)
	process.Env = append(os.Environ(), runAsVarve+"=1", "VARVE_HOME="+home, "VARVE_ENDPOINT=", "VARVE_OUTPUT=")
	process.Env = append(process.Env, extra...)
	return process
}

func TestSwathVersionNamesTheBuiltInCopy(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	process := varveProcess(t, home, []string{"swath", "--version"})
	output, err := process.Output()
	if err != nil {
		t.Fatalf("varve swath --version: %v", err)
	}

	if !strings.Contains(string(output), "the copy built into varve") {
		t.Fatalf("varve swath --version = %q", output)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("varve swath opened the record: %v", err)
	}
}

// TestNewRootWithUsesInjectedMountLocatorForClientDisks checks that
// newRootWith threads MountLocator into the CLI host for client-side mount and
// marker inspection (storage add --machine and native path resolution through a
// server).
func TestNewRootWithUsesInjectedMountLocatorForClientDisks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX mount")
	}
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	backend, closeRecord, err := service.OpenBackendWith(t.Context(), home, version, testServiceOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	listener := httptest.NewServer(server.NewHandler(backend))
	t.Cleanup(listener.Close)

	disk := testtemp.NewDisk(t).Path
	atlas := filepath.Join(disk, "atlas")
	if err := os.Mkdir(atlas, 0o755); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	options := service.Options{
		MountLocator: func(_ context.Context, directory string) (mounts.Location, error) {
			calls.Add(1)
			relative, err := filepath.Rel(disk, directory)
			if err != nil || strings.HasPrefix(relative, "..") {
				return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "root"}, nil
			}
			if relative == "." {
				relative = ""
			}
			return mounts.Location{Point: disk, Path: filepath.ToSlash(relative), Mount: "disk0"}, nil
		},
	}

	t.Setenv("VARVE_ENDPOINT", listener.URL)
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("VARVE_MACHINE", "")
	t.Setenv("VARVE_OUTPUT", "")

	run := func(args ...string) (string, string, int) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		status := cli.Run(t.Context(), newRootWith(&stdout, &stderr, func() {}, options), args)
		return stdout.String(), stderr.String(), status
	}

	if _, stderr, status := run("machine", "add", "sandbox"); status != 0 {
		t.Fatalf("machine add sandbox: exit %d, stderr %q", status, stderr)
	}
	if _, stderr, status := run("storage", "add", disk, "--machine", "sandbox", "--slug", "scratch", "--write-marker"); status != 0 {
		t.Fatalf("storage add --machine sandbox: exit %d, stderr %q", status, stderr)
	}
	if _, err := os.Stat(filepath.Join(disk, localfs.MarkerName)); err != nil {
		t.Fatalf("marker not written at %s: %v", disk, err)
	}
	if _, stderr, status := run("register", "scratch:atlas", "--no-refresh"); status != 0 {
		t.Fatalf("register scratch:atlas: exit %d, stderr %q", status, stderr)
	}
	stdout, stderr, status := run("show", atlas)
	if status != 0 || !strings.Contains(stdout, "Path:           scratch:atlas\n") {
		t.Fatalf("show %s = exit %d, stdout %q, stderr %q; want scratch:atlas placed via marker", atlas, status, stdout, stderr)
	}
	if calls.Load() == 0 {
		t.Fatal("injected MountLocator was never called")
	}
}
