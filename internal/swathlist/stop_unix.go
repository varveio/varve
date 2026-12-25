// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathlist

import (
	"errors"
	"os"
	"syscall"
)

// Stop sends the child SIGTERM, once, and with it what the child started
// when it has a process group of its own; later calls report the first
// one's result. A child that has already exited is not an error.
func (child *InventoryChild) Stop() error {
	child.stop.Do(func() {
		child.stopErr = child.signal(syscall.SIGTERM)
	})
	return child.stopErr
}

// Kill ends the child at once, and with it what the child started when it
// has a process group of its own, for a child that Stop asked to stop and
// that has not. A child that has already exited is not an error.
func (child *InventoryChild) Kill() error {
	return child.signal(syscall.SIGKILL)
}

// signal sends signal to the child, or, when it has a process group of
// its own, to its group (signalGroup). A child that has exited is not an
// error.
func (child *InventoryChild) signal(signal syscall.Signal) error {
	if child.group != nil {
		return child.signalGroup(signal)
	}
	err := child.command.Process.Signal(signal)
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
