// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package testtemp

import (
	"errors"
	"os"
	"testing"
)

func denyRead(t *testing.T, path string, original os.FileMode, searchable bool) (func() error, error) {
	t.Helper()
	var mode os.FileMode
	if searchable {
		mode = original.Perm() &^ 0o444
	}
	if err := os.Chmod(path, mode); err != nil {
		return nil, err
	}
	restore := func() error { return os.Chmod(path, original) }
	return restore, nil
}

// UnreadableTree denies enumeration of folder until cleanup. On Unix the
// enumeration probe is sufficient to proceed with tests of descendants.
func UnreadableTree(t *testing.T, folder, _ string) {
	t.Helper()
	Unreadable(t, folder)
}

func symlinkPrivilegeMissing(error) bool {
	return false
}

func directoryLink(t *testing.T, target, link string) {
	t.Helper()
	Symlink(t, target, link)
}

func junction(string, string) error {
	return errors.ErrUnsupported
}

func socketFallbackDirectory() string {
	return "/var/tmp"
}
