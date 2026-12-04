// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/winhandle"
)

// resolveWorkingDirectory follows directory junctions, which os.Lstat can
// report as irregular and filepath.EvalSymlinks can therefore miss.
func resolveWorkingDirectory(directory string) (string, error) {
	opened, err := os.Open(directory)
	if err != nil {
		return "", err
	}
	defer opened.Close()

	return winhandle.FinalPath(windows.Handle(opened.Fd()), winhandle.VolumeNameDOS, winhandle.StripPrefix)
}
