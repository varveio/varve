// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"testing"
)

func holdRetentionFiles(t *testing.T, folder string) {
	t.Helper()

	// Go opens the manifest without FILE_SHARE_DELETE. Retention can read
	// around it but cannot remove it or its containing folder.
	file, err := os.Open(filepath.Join(folder, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
}
