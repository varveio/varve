// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
)

func runtimeSocketDirectory() string {
	if directory := os.Getenv("XDG_RUNTIME_DIR"); directory != "" {
		if info, err := os.Stat(directory); err == nil && info.IsDir() {
			return filepath.Join(directory, "varveio")
		}
	}

	return ""
}
