// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathlist

import (
	"errors"
	"os"
	"syscall"
)

// Stop sends the child SIGTERM, once; later calls report the first one's
// result. A child that has already exited is not an error.
func (child *InventoryChild) Stop() error {
	child.stop.Do(func() {
		err := child.command.Process.Signal(syscall.SIGTERM)
		if !errors.Is(err, os.ErrProcessDone) {
			child.stopErr = err
		}
	})
	return child.stopErr
}
