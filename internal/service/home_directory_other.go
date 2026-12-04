// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package service

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

func resolveHomeDirectory(directory string) (string, error) {
	return filepath.EvalSymlinks(directory)
}

func absoluteHomePath(directory string) (string, error) {
	return filepath.Abs(directory)
}

// namedDirectory returns the absolute path of the directory a relative path
// names. The system's own lookup of the relative path decides: when it
// fails for any reason but absence, so does this, and an absolute path is
// returned for an existing directory only when it is that same directory.
// The path is read from the directory the process is really in, not from
// the spelling the shell gave it, since a ".." after a symbolic link leads
// somewhere else.
func namedDirectory(relative string) (string, error) {
	working, err := os.Getwd()
	if err != nil {
		return "", err
	}
	physical, err := filepath.EvalSymlinks(working)
	if err != nil {
		return "", err
	}
	joined := physical + string(filepath.Separator) + relative

	reached, err := os.Stat(relative)
	if errors.Is(err, fs.ErrNotExist) {
		return filepath.Clean(joined), nil
	}
	if err != nil {
		return "", err
	}

	real, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", err
	}
	named, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !os.SameFile(reached, named) {
		return "", fmt.Errorf("%s does not name one directory", relative)
	}

	return real, nil
}
