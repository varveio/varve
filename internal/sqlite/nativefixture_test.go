// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"path/filepath"
	"runtime"
	"strings"
)

// nativeRemovalHome turns the removal record's machine path into a native path.
func nativeRemovalHome(path string) string {
	if runtime.GOOS == "windows" {
		return filepath.FromSlash(strings.TrimPrefix(path, "/"))
	}
	return path
}
