// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// searchMountedVolume opens an identified mounted volume for search.
// Ordinary reparse points end placement at the current directory.
func searchMountedVolume(parent int, name string) (*os.File, error) {
	volume, err := mountedVolumeName(parent, name)
	if errors.Is(err, errReparsePoint) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return openIdentifiedVolume(parent, name, volume, windows.FILE_TRAVERSE)
}
