// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package cli

import "path/filepath"

func resolveWorkingDirectory(directory string) (string, error) {
	return filepath.EvalSymlinks(directory)
}
