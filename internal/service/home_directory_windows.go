// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/winhandle"
)

// resolveHomeDirectory follows junctions as well as symbolic links.
// EvalSymlinks can miss junctions because Lstat reports them as irregular.
func resolveHomeDirectory(directory string) (string, error) {
	opened, err := os.Open(directory)
	if err != nil {
		return "", err
	}
	defer opened.Close()

	return winhandle.FinalPath(windows.Handle(opened.Fd()), winhandle.VolumeNameDOS, winhandle.StripPrefix)
}

// absoluteHomePath anchors ordinary relative paths at the physical working
// directory while keeping links in the supplied path. Windows otherwise
// normalizes ".." against the working directory's spelling first.
func absoluteHomePath(directory string) (string, error) {
	if filepath.VolumeName(directory) != "" || (directory != "" && os.IsPathSeparator(directory[0])) {
		return filepath.Abs(directory)
	}

	working, err := resolveHomeDirectory(".")
	if err != nil {
		return "", err
	}
	return filepath.Join(working, directory), nil
}

func namedDirectory(relative string) (string, error) {
	absolute, err := absoluteHomePath(relative)
	if err != nil {
		return "", err
	}

	resolved, err := resolveHomeDirectory(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return absolute, nil
	}
	return resolved, err
}
