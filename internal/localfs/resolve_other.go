// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package localfs

import (
	"path/filepath"

	"github.com/varveio/varve/internal/storage"
)

// InspectFilesystem resolves ancestor symlinks once while rejecting a symlink final target.
func (Inspector) InspectFilesystem(locator string) (storage.FilesystemRegistration, error) {
	return inspectFilesystem(locator, filepath.EvalSymlinks)
}
