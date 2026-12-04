// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"os"
)

// Stop closes the carrier pipe once. Later calls report the first result.
func (child *InventoryChild) Stop() error {
	child.stop.Do(func() {
		select {
		case <-child.Done():
			return
		default:
		}

		if child.carrier == nil {
			child.stopErr = errors.New("listing child has no carrier")
			return
		}
		if err := child.carrier.Close(); !errors.Is(err, os.ErrClosed) {
			child.stopErr = err
		}
	})
	return child.stopErr
}
