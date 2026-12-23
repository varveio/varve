// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"os"
)

// Kill ends the child at once, for a child that Stop asked to stop and
// that has not; what the child started ends with its job once the child
// has exited (startOwnedChild). A child that has already exited is not an
// error.
func (child *InventoryChild) Kill() error {
	err := child.command.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
