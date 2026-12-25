// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"strings"

	"github.com/varveio/varve/internal/fileuri"
)

// WindowsRelative reports whether path is base or under it, both clean: the
// same volume, compared without case as Windows does, then base's
// components to the letter. What follows base is joined by "/".
func WindowsRelative(base, path string) (string, bool) {
	baseVolume, baseRest := fileuri.WindowsVolume(base)
	volume, rest := fileuri.WindowsVolume(path)
	if baseVolume == "" || fileuri.FoldVolume(baseVolume) != fileuri.FoldVolume(volume) {
		return "", false
	}

	baseParts := fileuri.WindowsComponents(baseRest)
	parts := fileuri.WindowsComponents(rest)
	if len(parts) < len(baseParts) {
		return "", false
	}
	for i, component := range baseParts {
		if parts[i] != component {
			return "", false
		}
	}

	return strings.Join(parts[len(baseParts):], "/"), true
}
