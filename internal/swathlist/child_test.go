// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"os"
	"testing"
	"time"
)

// waitLimit bounds every wait for a helper process.
const waitLimit = 15 * time.Second

// childRoleVariable makes this test binary, started as a listing child,
// play the role it names (runChildRole); without it, it is RunChild.
const childRoleVariable = "SWATHLIST_TEST_CHILD_ROLE"

func TestMain(m *testing.M) {
	if IsChild(os.Args[1:]) {
		os.Exit(runChildRole(os.Getenv(childRoleVariable)))
	}

	os.Exit(runChildTests(m))
}

// thisChild is this test binary started as a listing child, in this
// process's environment as it is now, roles and all.
func thisChild(t *testing.T) Command {
	t.Helper()
	child, err := thisExecutable()
	if err != nil {
		t.Fatal(err)
	}
	return child
}

// thisExecutable is thisChild for a role, which has no test.
func thisExecutable() (Command, error) {
	executable, err := os.Executable()
	return Command{Path: executable, Args: []string{ChildArgument}, Env: os.Environ()}, err
}
