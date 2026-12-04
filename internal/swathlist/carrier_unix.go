// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathlist

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// carrierDescriptorVariable names the descriptor at which a child that
// follows its carrier inherits the read end of the carrier's pipe, and
// carrierAllowanceVariable how long it may take to stop once the carrier
// has ended.
const (
	carrierDescriptorVariable = "VARVE_INVENTORY_CARRIER_FD"
	carrierAllowanceVariable  = "VARVE_INVENTORY_CARRIER_ALLOWANCE"
)

// carrierGoneExit is the exit code of a child that FollowCarrier ended, as
// a shell reports a process that SIGTERM ended.
const carrierGoneExit = 128 + 15

// followCarrier passes child the read end of a pipe whose write end only
// this process holds, and returns both ends: the read end to close once
// the child runs, the write end to keep open until it has exited. The
// child sees the pipe end when this process ends, however it ends
// (FollowCarrier).
func followCarrier(child *exec.Cmd, allowance time.Duration) (*os.File, *os.File, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, nil, fmt.Errorf("make the carrier's pipe: %w", err)
	}

	child.ExtraFiles = append(child.ExtraFiles, read)
	descriptor := 2 + len(child.ExtraFiles)
	child.Env = append(child.Env,
		fmt.Sprintf("%s=%d", carrierDescriptorVariable, descriptor),
		fmt.Sprintf("%s=%s", carrierAllowanceVariable, allowance),
	)
	return read, write, nil
}

// FollowCarrier is, in a child started to follow the process that carries
// its listing (Workspace.StartInventory), ctx ended once that process has
// ended; the child exits when the allowance its carrier gave has passed
// since, whatever it is doing and whichever signals it ignores, so the
// owner lock it inherited is not held long for a carrier that is gone. In
// any other process it is ctx. It is called once, before anything else
// runs; a later call is ctx. It returns no error on Unix.
func FollowCarrier(ctx context.Context) (context.Context, error) {
	descriptorValue := os.Getenv(carrierDescriptorVariable)
	allowanceValue := os.Getenv(carrierAllowanceVariable)
	if descriptorValue == "" {
		return ctx, nil
	}
	_ = os.Unsetenv(carrierDescriptorVariable)
	_ = os.Unsetenv(carrierAllowanceVariable)

	descriptor, err := strconv.Atoi(descriptorValue)
	if err != nil || descriptor <= ownerDescriptor {
		return ctx, nil
	}
	allowance, err := time.ParseDuration(allowanceValue)
	if err != nil {
		return ctx, nil
	}
	syscall.CloseOnExec(descriptor)
	carrier := os.NewFile(uintptr(descriptor), "carrier")

	followed, stop := context.WithCancel(ctx)
	go func() {
		// The carrier never writes: the read ends when the last write
		// end has closed, which is the carrier's.
		_, _ = io.Copy(io.Discard, carrier)
		stop()
		time.Sleep(allowance)
		os.Exit(carrierGoneExit)
	}()
	return followed, nil
}
