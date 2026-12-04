// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sqlite

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRecordFolderLinkClassification(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	err := refuseLinkedRecord(filepath.Join(link, "varve.db"))
	if want := linkedFolderRefusal(link).Error(); err == nil || err.Error() != want {
		t.Errorf("linked folder refusal = %v, want %q", err, want)
	}

	// A Unix special file in the folder position gets the native lookup error.
	pipe := filepath.Join(root, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	err = refuseLinkedRecord(filepath.Join(pipe, "varve.db"))
	if !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("FIFO in folder position = %v, want ENOTDIR", err)
	}
}
