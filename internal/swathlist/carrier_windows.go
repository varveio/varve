// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// carrierDescriptorVariable names the inherited read end of the carrier's
// pipe, carrierAllowanceVariable how long the child may take to stop once
// the pipe has ended, and carrierGoneExit is the exit code of a child that
// FollowCarrier ended, as on Unix.
const (
	carrierDescriptorVariable = "VARVE_INVENTORY_CARRIER_FD"
	carrierAllowanceVariable  = "VARVE_INVENTORY_CARRIER_ALLOWANCE"
	carrierGoneExit           = 128 + 15
)

// followCarrier passes child an inheritable copy of the read end of a pipe
// whose write end only this process holds, and returns that copy, to close
// once the child runs, and the write end, to keep open until it has
// exited. Stop closes the write end. This process's death ends the child
// through its job (startOwnedChild) without waiting for the pipe.
func followCarrier(child *exec.Cmd, allowance time.Duration) (*os.File, *os.File, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, nil, fmt.Errorf("make the carrier's pipe: %w", err)
	}
	defer read.Close()

	handle, err := passHandle(child, read, carrierDescriptorVariable)
	if err != nil {
		_ = write.Close()
		return nil, nil, fmt.Errorf("pass the carrier's pipe: %w", err)
	}
	child.Env = append(child.Env, fmt.Sprintf("%s=%s", carrierAllowanceVariable, allowance))
	return os.NewFile(uintptr(handle), "inherited carrier"), write, nil
}

// FollowCarrier is, in a listing child that follows its carrier, ctx ended
// once the carrier's pipe has ended (Stop); the child exits when the
// allowance its carrier gave has passed since, whatever it is doing. In
// any other process it is ctx. A carrier's pipe that was passed but cannot
// be taken (takeHandle) is an error. It is called once, before anything
// else runs.
func FollowCarrier(ctx context.Context) (context.Context, error) {
	handle, err := takeHandle(carrierDescriptorVariable)
	if handle == 0 {
		return ctx, err
	}
	carrier := os.NewFile(uintptr(handle), "carrier")
	allowance, err := time.ParseDuration(os.Getenv(carrierAllowanceVariable))
	_ = os.Unsetenv(carrierAllowanceVariable)
	if err != nil {
		_ = carrier.Close()
		return ctx, nil
	}

	followed, stop := context.WithCancel(ctx)
	go func() {
		_, _ = io.Copy(io.Discard, carrier)
		_ = carrier.Close()
		stop()
		time.Sleep(allowance)
		os.Exit(carrierGoneExit)
	}()
	return followed, nil
}
