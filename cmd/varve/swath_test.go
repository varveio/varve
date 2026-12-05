// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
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

func TestMain(m *testing.M) {
	// The tests add Filesystems at temporary folders, never the top of a
	// mount: each folder is taken as the top of its own, also in each varve
	// this binary plays, so that no inventory lists the disk that holds them.
	localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	})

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
		main()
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
