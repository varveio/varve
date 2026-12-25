// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"strings"

	"github.com/varveio/varve/internal/fileuri"
)

// MountKey compares mount paths in the selected platform's spelling.
// Windows accepts either separator and ignores case and a terminal separator.
func MountKey(path string, windows bool) string {
	if !windows {
		return path
	}

	path = fileuri.FoldVolume(strings.ReplaceAll(path, "\\", "/"))
	if path != "/" {
		path = strings.TrimRight(path, "/")
	}
	return path
}
