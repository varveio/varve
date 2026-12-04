// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !(aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris || windows)

package cli

import "os"

func fileTerminalSize(*os.File) (int, int, bool) {
	return 0, 0, false
}
