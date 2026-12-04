// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "io"

// screenOf already identifies console handles on Windows, where they
// belong to the process's attached console.
func sameTerminal(_, _ io.Writer) bool {
	return true
}
