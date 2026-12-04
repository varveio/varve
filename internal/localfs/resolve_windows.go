// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"path/filepath"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/storage"
)

// InspectFilesystem rejects a symlink final target. On Windows it refuses
// reparse points in the ancestors as well.
func (Inspector) InspectFilesystem(locator string) (storage.FilesystemRegistration, error) {
	path, _, err := parseFileURI(locator)
	if err != nil {
		return storage.FilesystemRegistration{}, err
	}
	selected, err := openDirectoryFile(filepath.Clean(path))
	if err != nil {
		return storage.FilesystemRegistration{}, apierr.New(apierr.CodeInvalidRequest, "filesystem locator must name an existing non-symlink directory", nil)
	}
	defer selected.Close()

	return storage.FilesystemRegistration{
		DeclaredLocator: locator,
		CurrentLocator:  fileuri.FromPath(filepath.Clean(path)),
	}, nil
}
