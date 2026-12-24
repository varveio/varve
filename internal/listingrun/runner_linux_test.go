// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// TestOwnProcessGroupIsTheChildsGroup runs a listing whose child is a shell
// that writes its process ID and its process group, then exits. With
// Options.OwnProcessGroup the child leads a group of its own; by default it
// is in this process's group.
func TestOwnProcessGroupIsTheChildsGroup(t *testing.T) {
	const script = `read -r pid name state parent group rest < "/proc/$$/stat" && echo "$pid $group" > "$0"`
	for _, ownGroup := range []bool{false, true} {
		t.Run(fmt.Sprintf("OwnProcessGroup=%t", ownGroup), func(t *testing.T) {
			said := filepath.Join(t.TempDir(), "said")
			runner := newRunner(t, Options{
				Home:            t.TempDir(),
				Bindings:        contextBindings{},
				Program:         func() (string, error) { return "/bin/sh", nil },
				Arguments:       []string{"-c", script, said},
				StopAllowance:   time.Second,
				OwnProcessGroup: ownGroup,
			})
			process, err := runner.Hold(extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}, extid.Payload{})
			if err != nil {
				t.Fatal(err)
			}
			defer process.Release()
			// The shell exits without saying how a listing ended.
			if err := process.Run(t.Context(), storage.ListingTarget{Root: t.TempDir()}, 1); !errors.Is(err, swathlist.ErrListingLost) {
				t.Fatalf("Run = %v, want ErrListingLost", err)
			}

			content, err := os.ReadFile(said)
			if err != nil {
				t.Fatal(err)
			}
			var pid, group int
			if _, err := fmt.Sscan(string(content), &pid, &group); err != nil {
				t.Fatal(err)
			}
			want := syscall.Getpgrp()
			if ownGroup {
				want = pid
			}
			if group != want {
				t.Fatalf("the child's process group = %d, want %d", group, want)
			}
		})
	}
}

// ignoreChildExits names the variable under which this test binary, run
// again by TestAFailedExitObservationIsRunsErrorAlone, ignores SIGCHLD.
const ignoreChildExits = "VARVE_TEST_IGNORE_SIGCHLD"

// TestAFailedExitObservationIsRunsErrorAlone lists a folder of one file in
// a child with a process group of its own, in this test binary run again
// with SIGCHLD ignored, so that the kernel reaps the child as it exits and
// its exit cannot be observed before that. Run returns that failure, and
// the attempt has completed, as the child said.
func TestAFailedExitObservationIsRunsErrorAlone(t *testing.T) {
	if os.Getenv(ignoreChildExits) == "" {
		command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
		command.Env = append(os.Environ(), ignoreChildExits+"=1")
		output, err := command.CombinedOutput()
		if err != nil || !strings.Contains(string(output), "--- PASS: "+t.Name()) {
			t.Fatalf("the test with SIGCHLD ignored: %v\n%s", err, output)
		}
		return
	}
	signal.Ignore(syscall.SIGCHLD)

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := newRunner(t, Options{
		Home:            t.TempDir(),
		Bindings:        contextBindings{},
		Program:         os.Executable,
		Arguments:       []string{swathlist.ChildArgument},
		Environment:     os.Environ,
		StopAllowance:   time.Second,
		OwnProcessGroup: true,
	})
	process, err := runner.Hold(extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}, extid.Payload{})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Release()

	err = process.Run(t.Context(), storage.ListingTarget{Root: root}, 1)
	if !errors.Is(err, syscall.ECHILD) {
		t.Fatalf("Run = %v, want the failure to observe the child's exit", err)
	}
	if outcome := process.Outcome(1); outcome == nil || *outcome != (storage.ListingOutcome{}) {
		t.Fatalf("the attempt's outcome = %+v, want completed", outcome)
	}
}
