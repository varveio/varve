// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"path/filepath"
)

// heldSocketAddress uses the held directory descriptor so a rename or
// replacement of the directory path cannot redirect the socket address.
func heldSocketAddress(directory int, socketPath string) (string, bool) {
	return fmt.Sprintf("/proc/self/fd/%d/%s", directory, filepath.Base(socketPath)), true
}
