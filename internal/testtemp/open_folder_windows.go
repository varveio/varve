// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testtemp

import (
	"errors"
	"testing"

	"golang.org/x/sys/windows"
)

// SkipOpenFolderRename skips when a fixture cannot move a directory holding open files.
func SkipOpenFolderRename(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Skip("Windows refuses to rename a folder with open files inside")
	}
}
