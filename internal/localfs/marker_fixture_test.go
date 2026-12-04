// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func readStagedMarker(t *testing.T, root, staged string) ([]byte, error) {
	t.Helper()
	if runtime.GOOS != "windows" {
		return os.ReadFile(filepath.Join(root, staged))
	}

	// The publisher holds DELETE access on this file. Use a reader
	// that shares that access while checking that the bytes are complete.
	parent, err := OpenSearchDirectory(t.Context(), root)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	marker, err := openFileAt(int(parent.Fd()), staged)
	if err != nil {
		return nil, err
	}
	defer marker.Close()

	return io.ReadAll(marker)
}
