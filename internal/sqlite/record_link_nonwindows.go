// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package sqlite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// refuseLinkedRecord checks the folder and record entries by name for
// symlinks, non-regular files, and extra hard links where a link count is
// available. An absent folder or entry passes, and nothing is changed.
func refuseLinkedRecord(path string) error {
	directory := filepath.Dir(path)
	info, err := os.Lstat(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect record folder: %w", err)
	}
	if linkedRecordFolder(info.Mode()) {
		return linkedFolderRefusal(directory)
	}

	entries := []string{path}
	for _, suffix := range recordEntrySuffixes {
		entries = append(entries, path+suffix)
	}
	for _, entry := range entries {
		info, err := os.Lstat(entry)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect database: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return symlinkRefusal(entry)
		}
		if !info.Mode().IsRegular() {
			return notRegularRefusal(entry)
		}
		if links, known := linkCount(info); known && links > 1 {
			return hardLinkRefusal(entry, links)
		}
	}

	return nil
}

// sidecarDeleted reports false: only Windows refuses access to a file
// because it is being deleted.
func sidecarDeleted(path string, err error) bool {
	return false
}
