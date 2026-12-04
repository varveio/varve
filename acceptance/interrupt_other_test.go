// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package acceptance

import (
	"context"
	"os"
	"os/exec"
)

func runWithPrivateConsole() {}

func prepareBackgroundInterrupt(_ *exec.Cmd) {}

func sendBackgroundInterrupt(_ context.Context, process *os.Process) error {
	return process.Signal(os.Interrupt)
}

func killAfterInterruptFailure(process *os.Process) error {
	return process.Kill()
}

func runBackgroundInterruptHelper() {}
