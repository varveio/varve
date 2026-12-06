// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package acceptance

import (
	"os"
	"path/filepath"
	"syscall"
)

// makeHole makes file size bytes long without writing: the disk keeps the
// length and gives the hole no space where it can.
func makeHole(file *os.File, size int64) error {
	return file.Truncate(size)
}

func syncFilesystems() error {
	syscall.Sync()
	return nil
}

// chmodBits are the bits of a mode that chmod sets: the permissions, and
// the sticky, setgid and setuid bits, which a folder's restored mode keeps.
const chmodBits = os.ModePerm | os.ModeSticky | os.ModeSetgid | os.ModeSetuid

// denyReading gives path mode 000 and returns what gives it back the mode
// it had.
func denyReading(path string) (func() error, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0); err != nil {
		return nil, err
	}

	return func() error { return os.Chmod(path, info.Mode()&chmodBits) }, nil
}

// holdFile leaves the folder of path listable and not searchable, so that
// its names are listed and none can be looked at, and returns what gives
// the folder back its mode.
func holdFile(path string) (func() error, error) {
	if _, err := os.Lstat(path); err != nil {
		return nil, err
	}
	folder := filepath.Dir(path)
	info, err := os.Stat(folder)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(folder, info.Mode()&chmodBits&^0o111); err != nil {
		return nil, err
	}

	return func() error { return os.Chmod(folder, info.Mode()&chmodBits) }, nil
}
